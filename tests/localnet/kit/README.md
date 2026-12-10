# localnet kit — run the network tests of v2.3.0 on your own machine

A few scripts around the harness in the directory above (`tests/localnet`, [README](../README.md)). The harness
starts a local network of nine nodes (seven validators, two full nodes; five validators on a fork of a mainnet
export) and drives it through restarts, crashes, state sync, the move from v2.2.1 to v2.3.0 and hundreds of
transactions, comparing the app hash of all nodes on every block. The kit downloads the release binaries the harness needs, checks their sha256 and runs the harness with ready
settings. No Go and no build are needed: the runs use the same release binaries a validator installs.

Who it is for:

- **validators**: see with your own eyes that the release binary of v2.3.0 for your system starts a network from a
  migrated export, survives what a network goes through, and carries the state of contracts across the move; rehearse
  the move on an export of your own node;
- **developers**: a local network of v2.3.0 that stays up (`devnet.sh`), with or without the state of mainnet, to
  try a contract, a client or an indexer against it.

## Requirements

- Linux x86_64. glibc 2.34 or later (Ubuntu 22.04, Debian 12 and later) runs the `default` builds; with glibc 2.31
  (Ubuntu 20.04) the kit takes the `glibc2.31` builds by itself. `getconf GNU_LIBC_VERSION` shows yours.
- `bash`, `curl`, `jq`, `python3` 3.8 or later (standard library only), `setsid` (util-linux), `rsync`, `openssl`
  (S33), `tar`, `gzip`, `diff`/`cmp`, `sha256sum` and the rest of coreutils. On Debian or Ubuntu:
  `apt install curl jq python3 rsync openssl util-linux`.
- Optional: `node` 18 or later and `npm` for the CosmJS wallets of S32 (`fetch.sh --js`); Go 1.25 or later and a C
  compiler for S28 (`build-next.sh`).
- Disk: about 350 MB for the binaries of one build (1.2 GB with both builds, `--ibc` and `--js`). A run of G1, G2, G3 or F1
  takes up to 1 GB in `RUNS_DIR`; G4 and F2 copy the mainnet state to every node, up to 45 GB each. Do not put
  `RUNS_DIR` on tmpfs (`/tmp` on many systems).
- CPU and memory: a run of G1, G3 or F1 holds about 4 GB of memory (nine nodes) and keeps one to two cores busy on
  average, with bursts during restarts and state sync; G4 and F2 need more, as every node loads the mainnet state.
  Two runs at once (`JOBS`, 2) fit on 4 cores and 16 GB.
- Ports on 127.0.0.1: each run takes 410 ports from its `PORT_BASE` (see the table of runs); a devnet from 31000.
  Nothing listens on other interfaces.

Nothing is installed into the system: the binaries stay in `bin/`, and the wrappers `bin/axmd-*` point each one to
its own libwasmvm, whatever is in `/lib`. A node of yours on the same machine is not touched, as long as its ports
differ. The client commands of `axmd` may create default config files in `~/.axmd` if they are missing; existing
files there are not changed.

## Quick start

```bash
git clone https://github.com/axiome-pro/axm-node && cd axm-node/tests/localnet/kit
./fetch.sh            # binaries and the test contract into bin/, sha256 checked (about 350 MB)
./run.sh F1           # the move through an export, as axiome-1 moves to axiome-3: about 70 minutes, in the background
./results.sh          # the outcome so far
```

A good result: `UNEXPECTED` is 0. `results.sh` exits with 1 when it is not.

```
F1     finished  N results: N PASS, 0 FAIL as expected, 0 UNEXPECTED (build default, started ...)
```

The default matrix (F1 and G3, plus F2 when `FORK_EXPORT` is set), two runs at a time:

```bash
nohup ./matrix.sh >matrix.log 2>&1 &
```

## Fetching

`fetch.sh` downloads into `bin/` (ignored by git) and checks every file against the sha256 in the table at the top of
the script. A file that is already there with the right hash is not fetched again, so a second run is quick. A file
with another hash is refused, removed, and the script exits with 1; nothing it refused is ever run.

| Option | |
|---|---|
| (none) | the release builds that fit the glibc of this machine, libwasmvm 2.3.7 and 1.5.0, the test contract |
| `--build default\|glibc2.31\|all` | another build, or both |
| `--ibc` | `rly` 2.5.2, `hermes` 1.13.2, `osmosisd` 32.0.1 from their GitHub releases, for the IBC scenarios S29, S34, S35 (about 400 MB) |
| `--js` | `npm ci` of `../jscheck/package.json` into `bin/js` (CosmJS 0.32.4), for S32; install scripts are not run |
| `--from <dir>` | no network: the files from a directory, under the names of the table (as in `bin/dl`) |
| `--base-url <url>` | every file from `<url>/<name>`: a mirror of `bin/dl` |

Where the files come from:

| File | Source |
|---|---|
| `axmd` v2.3.0 (`default`, `glibc2.31`) | the release, `https://axiome.fra1.cdn.digitaloceanspaces.com/axmd/` |
| `axmd` v2.2.1 (`default`; `glibc2.3.2` for the `glibc2.31` build) | the release of `axiome-1`, same place |
| libwasmvm 2.3.7 | same place, `libwasmvm.x86_64.so-2.3.7` |
| libwasmvm 1.5.0 | the [wasmvm v1.5.0](https://github.com/CosmWasm/wasmvm/releases/tag/v1.5.0) release |
| test contract | `hackatom.wasm` of `x/wasm/keeper/testdata` of wasmd v0.60.11 (the version in `go.mod`) |
| `rly`, `hermes`, `osmosisd` | the GitHub releases of cosmos/relayer, informalsystems/hermes, osmosis-labs/osmosis |

`bin/VERSIONS.txt` lists what is in `bin/`: the version each binary reports and its sha256.

## Runs

A run is one start configuration of the harness and the list of scenarios it goes through, on one network. What each
scenario does and checks: the table "Scenarios" of the [harness README](../README.md).

| Run | What it does | Ports | Time |
|---|---|---|---|
| F1 | a network on v2.2.1 from height 1 moves to v2.3.0 through an export (S12: the plan `FORK_PLAN` halts it, three nodes export, `scripts/migrate-genesis-axiome-3.py` makes the genesis, v2.3.0 starts a new chain-id at the next height); then everything else on the new network; in the end the rollback to the old network | 30000 | ~70 min |
| F2 | the same on a fork of a mainnet export (`FORK_EXPORT`): the contracts, pools, tokens and referral tree of mainnet in the new network, queried and used before and after the move | 30500 | ~80 min |
| G3 | a network that starts on v2.3.0 above height 1 (at 1 000 000), as `axiome-3` does: restarts, crashes, state sync, the contract of CosmWasm 2 (S33), the message types no other scenario sends (S36), time-driven state (S37), nodes with other local settings (S38) | 29000 | ~20 min |
| G1 | a network on v2.2.1 from height 1, upgraded in place to v2.3.0, then a new network from an export | 28000 | ~22 min |
| G2 | as G1, but the network is relaunched from an export at height 1 000 000 before the upgrade | 28500 | ~25 min |
| G4 | a fork of a mainnet export, upgraded in place | 29500 | ~35 min |

Times are from a 32-core machine running four runs at once.

Expected results:

| Run | Results |
|---|---|
| G3 | 16 PASS |
| F1 | 33 PASS after a plain `./fetch.sh`; 65 PASS with everything below |
| F2 | 28 PASS after a plain `./fetch.sh`; 60 PASS with everything below (F2 has no S23 and S30: they need operator keys a fork does not have) |
| G1 | 22: 20 PASS, 2 FAIL as expected |
| G2 | 22: 17 PASS, 5 FAIL as expected |
| G4 | 22: 17 PASS, 5 FAIL as expected |

- F1 and F2 grow with what is fetched: `--ibc` adds S29 (8 results) and, where `hermes` starts, S34 and S35 (13);
  `--js` adds S32 (2); `build-next.sh` adds S28 and the checks after it (9). A scenario of several steps records a
  result per step. The kit never runs S22: it needs a second build of v2.3.0 that the kit does not have.
- The release of `hermes` needs glibc 2.38 (Ubuntu 24.04, Debian 13). On an older system `fetch.sh --ibc` says so,
  and the runs skip S34 and S35; S29, IBC transfers relayed by `rly`, runs everywhere.
- **F1, F2 and G3** are the path of `axiome-3`: a new network on v2.3.0 from a migrated export. There must be no
  FAIL at all.
- **G1, G2 and G4** test an upgrade in place, a path `axiome-1` does not take. Their FAILs come from known defects of
  v2.2.1 and the IAVL it uses, and the harness marks them `as-expected`:
  - G1, 2 FAIL: state sync before the upgrade (S6 a new node, S7 a validator). A snapshot of v2.2.1 has no contract
    code, and the restored node diverges. v2.3.0 removes this defect: after the upgrade in place the same checks
    pass.
  - G2 and G4, 5 FAIL: a network started above height 1 on IAVL 1.1.3 or older ([IAVL #943](https://github.com/cosmos/iavl/issues/943)):
    S3, S6 and S7 before the upgrade, S8 and S7 after it. The upgrade in place to v2.3.0 does **not** cure such a
    network: state sync still fails after it. Only a new network started on v2.3.0 from an export cures it (the
    last phase of G2 and G4 shows it), which is what the move to `axiome-3` does.
  - The section "Expectations" of the [harness README](../README.md) has the whole table.
- `UNEXPECTED` is the only alarm. Its text and `run.log` around it say what went wrong. The scenarios of a run share
  one network, so a failure may drag the next ones down with it: look at the first one.

Another build, or a second run of the same kind next to the first (its own directory and ports):

```bash
BUILD=glibc2.31 ./run.sh G3          # needs ./fetch.sh --build all on a machine with glibc 2.34+
PORT_BASE=27000 ./run.sh F1-b
```

A run remembers its build and ports (`kit.env` in its directory); the other scripts take them from there.

## Rehearsal on a mainnet export

F2 (and G4) start from an export of `axiome-1`: the network gets the state of mainnet, with the five largest
validators played by local nodes. This is the closest rehearsal of the move: the real contracts, pools and referral
tree go through `migrate-genesis-axiome-3.py` and v2.3.0, and the harness checks that their answers do not change.

`axmd export` reads the data of a **stopped** node. Never stop your validator for it. Use a full node that does not
sign, or a copy of the data directory of a node (copied while it is stopped, or from a filesystem snapshot):

```bash
# on a stopped non-validator node of axiome-1, with the v2.2.1 binary it runs
axmd export --home <home of that node> --output-document export.json
```

The export is a few hundred MB and holds the data of the accounts of the network: keep it to yourself. Then:

```bash
FORK_EXPORT=$PWD/export.json ./run.sh F2
```

F2 needs up to 45 GB in `RUNS_DIR` and takes about 80 minutes. `FORK_EXPORT` set in the environment also adds F2 to
the default `matrix.sh`.

## Developer network

```bash
./devnet.sh             # a local network on the release build of v2.3.0 that stays up
./devnet.sh fork        # the same with the state of a mainnet export (FORK_EXPORT)
./devnet.sh info        # endpoints (RPC, REST, gRPC), chain-id, test keys with funds, example commands
./devnet.sh status      # heights of the nodes
./devnet.sh down        # stop it; ./devnet.sh up starts it again with its state
./devnet.sh clean       # remove it
```

One validator and one full node (`rpc1`) with RPC, REST and gRPC on 127.0.0.1, chain-id `axm-localnet-1`, blocks of
1 s, no load and no scenarios. With `fork` the network starts at the height of the export with the state of mainnet,
migrated as for `axiome-3`, under the chain-id `axm-fork-local-2` (never `axiome-3`: a transaction signed for it must
not be valid on the real network); its first block takes minutes (every contract code is compiled). More in "Devnet"
of the [harness README](../README.md). It lives in
`RUNS_DIR/dev`, its ports begin at 31000 (`PORT_BASE=... ./devnet.sh` for others; it remembers them). Its keys are
test keys in a test keyring; `devnet.sh info` lists them with their funds. Do not use them anywhere else.

## Single scenarios

`ln.sh <run> <command>` runs a command of the harness with the settings of that run:

```bash
./ln.sh G3 status                 # nodes, heights, binaries
./ln.sh G3 up                     # start the network of the run again (after a run it is stopped, not removed)
./ln.sh G3 load start             # the background transaction load
./ln.sh G3 scenario S36 S37       # scenarios one by one
./ln.sh G3 results                # every result row of the run
./ln.sh G3 down                   # stop nodes, load and relayers
./ln.sh G3 help                   # all commands
```

A network from scratch, step by step (what `run` does at its start):

```bash
./ln.sh G3 init G3
./ln.sh G3 up
./ln.sh G3 contract               # the hackatom test contract; the load and many scenarios need it
./ln.sh G3 load start
./ln.sh G3 scenario S2 S6
```

- S28, S29 and S33–S38 need a network that runs v2.3.0: G3 at once, the others after the upgrade or the move.
- After a whole F1 or F2 the old network is in `nodes/` (the run ends with the rollback) and the new one in
  `new-network/`.
- Other settings of the harness (`FORK_VALIDATORS`, `FORK_DELAY`, `SNAPSHOT_INTERVAL` and the rest of "Environment"
  in its README) are taken from the environment too: `FORK_VALIDATORS=7 FORK_EXPORT=... ./run.sh F2`.

S28, the next upgrade in place of a network on v2.3.0, needs a binary with one more upgrade handler. Build it from
the checkout of the release (Go 1.25+, about a minute):

```bash
./build-next.sh       # → bin/next/bin/axmd-next; the next runs include S28
```

## Results and logs

```bash
./results.sh            # every run: state, counts, unexpected results
./results.sh F1 G3      # only these
```

`results.sh` counts the results of the last start of each run. In the directory of a run (`RUNS_DIR/<run>`):

- `run.log` — the course of the run, a `RESULT` line per scenario;
- `results.tsv` — all results (they accumulate across starts);
- `nodes/<node>/node.log` — the log of a node; `load.log` — the load;
- `contracts/` and other subdirectories — the records of scenarios: transactions, answers of the nodes.

## Stop and cleanup

```bash
./stop.sh F1                      # stop a run and every process of its network
./ln.sh F1 clean                  # remove the network of the run (nodes, keys); the results stay
rm -rf runs/f1                    # remove the run entirely
```

Stop runs only with `stop.sh` or `ln.sh <run> down`, never by name (`pkill axmd`): a node of yours or other programs
with the same names may run on the machine, and `stop.sh` stops only the processes of its own run. A new `run.sh`
of the same run removes its old network by itself.

## Settings

Set in the environment, or edit `env.sh`.

| Variable | Default | |
|---|---|---|
| `RUNS_DIR` | `kit/runs` | where the run directories live |
| `FORK_EXPORT` | — | an export of `axiome-1` made by v2.2.1, for F2, G4 and `devnet.sh fork` |
| `BUILD` | the one that fits the glibc of the machine | `default` or `glibc2.31` |
| `PORT_BASE` | by the table of runs; 31000 for the devnet | the first port of a run; it takes 410, all must be below 32768 (the ephemeral ports of Linux begin there) |
| `JOBS` | 2 | runs `matrix.sh` keeps going at once |
| `FORK_PLAN` | `2.3.0-fork` | the name of the plan with which S12 halts the old network |
| `JS_MODULES` | `bin/js/node_modules` | CosmJS for S32, made by `fetch.sh --js` |

## What the kit does not check

- The move on a real server: the service manager (systemd, cosmovisor), replacing `/lib/libwasmvm.x86_64.so`, the
  data of a node that has been running for years.
- Block times under blocks full up to the gas limit: the load of the harness is light.
- A network across several machines: all nodes run on 127.0.0.1, with no latency between them.

## Files

| | |
|---|---|
| `fetch.sh` | downloads and checks the binaries, makes the wrappers and `bin/VERSIONS.txt` |
| `run.sh` | one run in the background |
| `matrix.sh` | several runs, `JOBS` at a time; waits and prints the outcome |
| `results.sh` | the outcome of the runs |
| `ln.sh` | a command of the harness on the network of one run |
| `stop.sh` | stops a run and its processes |
| `devnet.sh` | the developer network |
| `build-next.sh` | the binary of S28 (needs Go) |
| `env.sh` | settings, sourced by the scripts |
| `bin/` | what `fetch.sh` made: `dl/` (the files as downloaded), the wrappers `axmd-new-<build>` and `axmd-old-<build>`, `libwasmvm-*/`, `rly`, `hermes`, `osmosisd`, `js/`; `next/` from `build-next.sh` |
| `runs/` | the runs |
