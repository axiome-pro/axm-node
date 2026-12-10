// querycheck sends the same queries to the nodes of a localnet over the three
// ways a client reaches a node: CometBFT abci_query, gRPC and REST. Used by
// scenario S22, where some nodes report the gas of queries and the others run a
// build that does not.
//
//	querycheck compare --height H <common flags>
//	    every query at height H on every node: the answers agree between the
//	    nodes, per transport; the nodes that report gas report it the same way
//	    over the three transports and agree on it, the others report nothing
//	querycheck load --seconds S --workers W <common flags>
//	    random queries on random nodes over random transports at the latest
//	    height, until S seconds pass; every query must succeed, except the
//	    heavy one on the nodes with a query gas limit
//
// Common flags: --node name=<n>,rpc=<url>,grpc=<host:port>,api=<url>,gas=<0|1>,limited=<0|1>
// (repeated), --addr, --contract, --tx (a hash), --block (a height). It prints
// a line per query (compare) or per transport (load) and the failures, and
// exits 1 if there are any.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/cosmos/cosmos-sdk/client/grpc/cmtservice"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	gogoproto "github.com/cosmos/gogoproto/proto"

	referraltypes "github.com/axiome-pro/axm-node/x/referral/types"
	stakingtypes "github.com/axiome-pro/axm-node/x/staking/types"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
)

const (
	heightHeader = "x-cosmos-block-height"
	gasHeader    = "x-cosmos-gas-used"
	restGas      = "Grpc-Metadata-X-Cosmos-Gas-Used"
	// a header check of baseapp that fails while a block is committed, on
	// every build; tolerated at the latest height
	headerRace = "context did not contain latest block height"
)

type node struct {
	name, rpc, grpc, api string
	gas, limited         bool
	conn                 *grpc.ClientConn
}

type query struct {
	name, path, rest string
	req              gogoproto.Message
	fails            bool // fails on every node
	heavy            bool // fails on the nodes with a query gas limit
}

func (q query) ok(n *node) bool { return !q.fails && !(q.heavy && n.limited) }

// answer is what a node answered over one transport.
type answer struct {
	ok   bool
	body string // value, response or error, to compare between nodes
	gas  string // the reported gas, "" if none
	err  string // the reason the request itself failed
}

func main() {
	if len(os.Args) < 2 {
		fail("usage: querycheck compare|load [flags]")
	}
	mode := os.Args[1]
	fs := flag.NewFlagSet(mode, flag.ExitOnError)
	var specs multi
	fs.Var(&specs, "node", "a node: name=,rpc=,grpc=,api=,gas=,limited=")
	addr := fs.String("addr", "", "an account")
	contract := fs.String("contract", "", "a hackatom contract")
	txHash := fs.String("tx", "", "the hash of an included transaction")
	block := fs.Int64("block", 1, "a block height to query")
	height := fs.Int64("height", 0, "compare: the height of the state to query")
	seconds := fs.Int("seconds", 60, "load: how long")
	workers := fs.Int("workers", 8, "load: parallel clients")
	depth := fs.Int("depth", 3, "the depth of the heavy recursive smart query")
	_ = fs.Parse(os.Args[2:])

	var nodes []*node
	for _, s := range specs {
		nodes = append(nodes, parseNode(s))
	}
	queries := querySet(*addr, *contract, *txHash, *block, *depth)

	switch mode {
	case "compare":
		os.Exit(compare(nodes, queries, *height))
	case "load":
		os.Exit(load(nodes, queries, time.Duration(*seconds)*time.Second, *workers))
	default:
		fail("unknown mode " + mode)
	}
}

func querySet(addr, contract, txHash string, block int64, depth int) []query {
	smart := func(msg string) *wasmtypes.QuerySmartContractStateRequest {
		return &wasmtypes.QuerySmartContractStateRequest{Address: contract, QueryData: []byte(msg)}
	}
	smartRest := func(msg string) string {
		return fmt.Sprintf("/cosmwasm/wasm/v1/contract/%s/smart/%s", contract, base64.URLEncoding.EncodeToString([]byte(msg)))
	}
	verifier := `{"verifier":{}}`
	recurse := fmt.Sprintf(`{"recurse":{"depth":%d,"work":50}}`, depth)
	invalid := `{"no_such_query":{}}`
	return []query{
		{name: "bank balance", path: "/cosmos.bank.v1beta1.Query/Balance",
			rest: "/cosmos/bank/v1beta1/balances/" + addr + "/by_denom?denom=uaxm",
			req:  &banktypes.QueryBalanceRequest{Address: addr, Denom: "uaxm"}},
		{name: "bank supply", path: "/cosmos.bank.v1beta1.Query/TotalSupply",
			rest: "/cosmos/bank/v1beta1/supply", req: &banktypes.QueryTotalSupplyRequest{}},
		{name: "auth account", path: "/cosmos.auth.v1beta1.Query/Account",
			rest: "/cosmos/auth/v1beta1/accounts/" + addr, req: &authtypes.QueryAccountRequest{Address: addr}},
		{name: "staking validators", path: "/axiome.staking.v1beta1.Query/Validators",
			rest: "/axiome/staking/v1beta1/validators", req: &stakingtypes.QueryValidatorsRequest{}},
		{name: "referral get", path: "/axiome.referral.v1beta1.Query/Get",
			rest: "/axiome/referral/v1beta1/get/" + addr, req: &referraltypes.GetRequest{AccAddress: addr}},
		{name: "wasm contract info", path: "/cosmwasm.wasm.v1.Query/ContractInfo",
			rest: "/cosmwasm/wasm/v1/contract/" + contract, req: &wasmtypes.QueryContractInfoRequest{Address: contract}},
		{name: "wasm smart", path: "/cosmwasm.wasm.v1.Query/SmartContractState",
			rest: smartRest(verifier), req: smart(verifier)},
		{name: "wasm smart recursive", path: "/cosmwasm.wasm.v1.Query/SmartContractState",
			rest: smartRest(recurse), req: smart(recurse), heavy: true},
		{name: "wasm smart unknown", path: "/cosmwasm.wasm.v1.Query/SmartContractState",
			rest: smartRest(invalid), req: smart(invalid), fails: true},
		{name: "tx get", path: "/cosmos.tx.v1beta1.Service/GetTx",
			rest: "/cosmos/tx/v1beta1/txs/" + txHash, req: &txtypes.GetTxRequest{Hash: txHash}},
		{name: "block", path: "/cosmos.base.tendermint.v1beta1.Service/GetBlockByHeight",
			rest: "/cosmos/base/tendermint/v1beta1/blocks/" + strconv.FormatInt(block, 10),
			req:  &cmtservice.GetBlockByHeightRequest{Height: block}},
	}
}

// ---------- compare

func compare(nodes []*node, queries []query, height int64) int {
	var failures []string
	for _, q := range queries {
		data, err := gogoproto.Marshal(q.req)
		if err != nil {
			fail(err.Error())
		}
		answers := map[string]map[string]answer{"abci": {}, "grpc": {}, "rest": {}}
		for _, n := range nodes {
			answers["abci"][n.name] = abciQuery(n, q.path, data, height)
			answers["grpc"][n.name] = grpcQuery(n, q.path, data, height)
			answers["rest"][n.name] = restQuery(n, q.rest, height)
		}
		bad := checkQuery(q, nodes, answers, true)
		gases := map[string]bool{}
		for _, n := range nodes {
			if g := answers["grpc"][n.name].gas; g != "" && q.ok(n) {
				gases[g] = true
			}
		}
		fmt.Printf("%-22s %-5s gas %s\n", q.name, map[bool]string{true: "ok", false: "FAIL"}[len(bad) == 0], keys(gases))
		failures = append(failures, bad...)
	}
	return report(failures)
}

// checkQuery checks the answers of the nodes to a query: success as expected,
// gas reported by the nodes that report it, the same over the transports of a
// node; with same, also the same answers and gas between the nodes.
func checkQuery(q query, nodes []*node, answers map[string]map[string]answer, same bool) []string {
	var bad []string
	add := func(format string, args ...any) { bad = append(bad, q.name+": "+fmt.Sprintf(format, args...)) }
	for transport, byNode := range answers {
		ref := map[bool]string{} // per outcome: the first answer
		refGas := ""
		for _, n := range nodes {
			a, found := byNode[n.name]
			if !found {
				continue
			}
			if a.err != "" {
				add("%s on %s: %s", transport, n.name, a.err)
				continue
			}
			if a.ok != q.ok(n) {
				add("%s on %s: ok=%v, expected %v: %.200s", transport, n.name, a.ok, q.ok(n), a.body)
				continue
			}
			if n.gas != (a.gas != "") {
				add("%s on %s: gas %q, the node reports gas: %v", transport, n.name, a.gas, n.gas)
			}
			if !same {
				continue
			}
			if r, seen := ref[a.ok]; !seen {
				ref[a.ok] = a.body
			} else if r != a.body {
				add("%s on %s answers differently: %.200s, others %.200s", transport, n.name, a.body, r)
			}
			if a.gas != "" && a.ok {
				if refGas == "" {
					refGas = a.gas
				} else if a.gas != refGas {
					add("%s on %s: gas %s, others %s", transport, n.name, a.gas, refGas)
				}
			}
		}
	}
	// the gas a node reports is the same over the three transports
	for _, n := range nodes {
		g := map[string]bool{}
		for transport := range answers {
			if a, found := answers[transport][n.name]; found && a.err == "" && a.gas != "" {
				g[a.gas] = true
			}
		}
		if len(g) > 1 && same {
			add("%s reports different gas over the transports: %s", n.name, keys(g))
		}
	}
	return bad
}

// ---------- load

func load(nodes []*node, queries []query, d time.Duration, workers int) int {
	type count struct{ ok, races int }
	var (
		mu       sync.Mutex
		counts   = map[string]*count{"abci": {}, "grpc": {}, "rest": {}}
		failures []string
		wg       sync.WaitGroup
	)
	deadline := time.Now().Add(d)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			r := rand.New(rand.NewSource(seed))
			for time.Now().Before(deadline) {
				q := queries[r.Intn(len(queries))]
				n := nodes[r.Intn(len(nodes))]
				data, _ := gogoproto.Marshal(q.req)
				var a answer
				transport := []string{"abci", "grpc", "rest"}[r.Intn(3)]
				switch transport {
				case "abci":
					a = abciQuery(n, q.path, data, 0)
				case "grpc":
					a = grpcQuery(n, q.path, data, 0)
				case "rest":
					a = restQuery(n, q.rest, 0)
				}
				mu.Lock()
				if !a.ok && strings.Contains(a.body, headerRace) {
					counts[transport].races++
				} else if bad := checkQuery(q, []*node{n}, map[string]map[string]answer{transport: {n.name: a}}, false); len(bad) > 0 {
					failures = append(failures, bad...)
				} else {
					counts[transport].ok++
				}
				mu.Unlock()
			}
		}(int64(w) + 1)
	}
	wg.Wait()
	for _, t := range []string{"abci", "grpc", "rest"} {
		fmt.Printf("%-5s %d queries as expected, %d rejected by the header check of a commit\n", t, counts[t].ok, counts[t].races)
	}
	return report(failures)
}

// ---------- transports

func abciQuery(n *node, path string, data []byte, height int64) answer {
	u := fmt.Sprintf("%s/abci_query?path=%s&data=0x%s&height=%d", n.rpc, url.QueryEscape(`"`+path+`"`), hex.EncodeToString(data), height)
	resp, err := http.Get(u)
	if err != nil {
		return answer{err: err.Error()}
	}
	defer resp.Body.Close()
	var out struct {
		Result struct {
			Response struct {
				Code      uint32 `json:"code"`
				Log       string `json:"log"`
				Info      string `json:"info"`
				Value     string `json:"value"`
				Codespace string `json:"codespace"`
			} `json:"response"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return answer{err: err.Error()}
	}
	if len(out.Error) > 0 {
		return answer{err: string(out.Error)}
	}
	r := out.Result.Response
	a := answer{ok: r.Code == 0, body: fmt.Sprintf("%s/%d %s %s", r.Codespace, r.Code, r.Log, r.Value)}
	if r.Info != "" {
		g, found := strings.CutPrefix(r.Info, "gas_used=")
		if !found {
			return answer{err: "info " + r.Info}
		}
		a.gas = g
	}
	return a
}

func grpcQuery(n *node, path string, data []byte, height int64) answer {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if height > 0 {
		ctx = metadata.AppendToOutgoingContext(ctx, heightHeader, strconv.FormatInt(height, 10))
	}
	var header metadata.MD
	req, res := data, []byte(nil)
	err := n.conn.Invoke(ctx, path, &req, &res, grpc.Header(&header))
	a := answer{ok: err == nil}
	if g := header.Get(gasHeader); len(g) == 1 {
		a.gas = g[0]
	}
	if err != nil {
		s := status.Convert(err)
		a.body = fmt.Sprintf("%s %s", s.Code(), s.Message())
	} else {
		a.body = hex.EncodeToString(res)
	}
	return a
}

func restQuery(n *node, path string, height int64) answer {
	req, err := http.NewRequest(http.MethodGet, n.api+path, nil)
	if err != nil {
		return answer{err: err.Error()}
	}
	if height > 0 {
		req.Header.Set(heightHeader, strconv.FormatInt(height, 10))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return answer{err: err.Error()}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return answer{err: err.Error()}
	}
	// protojson, which writes the errors, puts spaces where the hash of the
	// binary says: two builds format the same error differently
	var v any
	if json.Unmarshal(body, &v) == nil {
		body, _ = json.Marshal(v)
	}
	return answer{ok: resp.StatusCode == http.StatusOK, gas: resp.Header.Get(restGas), body: fmt.Sprintf("%d %s", resp.StatusCode, bytes.TrimSpace(body))}
}

// rawCodec passes the bytes of requests and responses through.
type rawCodec struct{}

func (rawCodec) Marshal(v any) ([]byte, error) { return *v.(*[]byte), nil }
func (rawCodec) Unmarshal(data []byte, v any) error {
	*v.(*[]byte) = bytes.Clone(data)
	return nil
}
func (rawCodec) Name() string { return "proto" }

// ---------- helpers

func parseNode(spec string) *node {
	n := &node{}
	for _, kv := range strings.Split(spec, ",") {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "name":
			n.name = v
		case "rpc":
			n.rpc = v
		case "grpc":
			n.grpc = v
		case "api":
			n.api = v
		case "gas":
			n.gas = v == "1"
		case "limited":
			n.limited = v == "1"
		default:
			fail("unknown node field " + k)
		}
	}
	conn, err := grpc.NewClient(n.grpc, grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(rawCodec{})))
	if err != nil {
		fail(err.Error())
	}
	n.conn = conn
	return n
}

func report(failures []string) int {
	if len(failures) == 0 {
		return 0
	}
	for _, f := range failures {
		fmt.Println("FAIL " + f)
	}
	return 1
}

func keys(m map[string]bool) string {
	var s []string
	for k := range m {
		s = append(s, k)
	}
	sort.Strings(s)
	if len(s) == 0 {
		return "-"
	}
	return strings.Join(s, ",")
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, " ") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func fail(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(2)
}
