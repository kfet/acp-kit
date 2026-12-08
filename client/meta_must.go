package client

import acp "github.com/coder/acp-go-sdk"

// mustMeta converts a _meta map built by this package into acp.Meta.
// Every value placed in such a map is a string, a map of strings, a
// []acp.ContentBlock or a value already decoded from JSON (never
// consumer-supplied Config.ClientMeta, which supervise.go checks), so encoding
// cannot fail; a failure is a programming error, hence the panic. A nil or
// empty map yields nil so the field stays absent on the wire.
func mustMeta(m map[string]any) acp.Meta {
	if len(m) == 0 {
		return nil
	}
	meta, err := acp.NewMeta(m)
	if err != nil {
		panic("client: _meta not JSON-encodable: " + err.Error())
	}
	return meta
}
