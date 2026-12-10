package wasm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	errorsmod "cosmossdk.io/errors"
	txsigning "cosmossdk.io/x/tx/signing"
	"cosmossdk.io/x/tx/signing/aminojson"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// The protos of wasmd mark AcceptedMessagesFilter.messages, a repeated bytes
// field, with (amino.encoding) = "inline_json", and the amino JSON encoder of
// x/tx v0.14 takes inline_json only on a single bytes field: the sign bytes of
// a grant with that filter fail ("unsupported type *dynamicpb.dynamicList"), so
// a wallet that signs in amino JSON (Ledger) cannot make the grant. The legacy
// amino codec of wasmd writes each message of the list inline, as JSON.
//
// ProvideAminoJSONSignMode replaces the LEGACY_AMINO_JSON handler of x/auth/tx
// (a custom handler of the same mode overrides the default one) with the same
// handler whose inline_json also takes a list. Everything else is encoded as by
// the default handler: the same file resolver, the default type resolver,
// enums as numbers. Sign bytes are consensus: the ante handler verifies with
// this handler.
func ProvideAminoJSONSignMode(fileResolver txsigning.ProtoFileResolver) func() []txsigning.SignModeHandler {
	return func() []txsigning.SignModeHandler {
		enc := aminojson.NewEncoder(aminojson.EncoderOptions{FileResolver: fileResolver, EnumAsString: false})
		enc = enc.DefineFieldEncoding("inline_json", inlineJSON)
		return []txsigning.SignModeHandler{
			aminojson.NewSignModeHandler(aminojson.SignModeHandlerOptions{FileResolver: fileResolver, Encoder: &enc}),
		}
	}
}

// inlineJSON writes a bytes field holding JSON as that JSON, and a repeated one
// as a list of them.
func inlineJSON(_ *aminojson.Encoder, v protoreflect.Value, w io.Writer) error {
	switch x := v.Interface().(type) {
	case []byte:
		return writeInlineJSON(x, w)
	case protoreflect.List:
		if _, err := io.WriteString(w, "["); err != nil {
			return err
		}
		for i := 0; i < x.Len(); i++ {
			if i > 0 {
				if _, err := io.WriteString(w, ","); err != nil {
					return err
				}
			}
			if err := writeInlineJSON(x.Get(i).Bytes(), w); err != nil {
				return err
			}
		}
		_, err := io.WriteString(w, "]")
		return err
	default:
		return fmt.Errorf("unsupported type %T", x)
	}
}

// writeInlineJSON writes bz as the inline_json encoder of x/tx does: decoded
// and encoded again, which sorts the keys of objects.
func writeInlineJSON(bz []byte, w io.Writer) error {
	var obj interface{}
	if err := json.Unmarshal(bz, &obj); err != nil {
		return errorsmod.Wrap(errors.New("invalid JSON bytes"), "could not normalize JSON")
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	_, err = w.Write(out)
	return err
}
