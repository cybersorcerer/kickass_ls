package lsp

import "encoding/json"

// requestMessage is an incoming JSON-RPC request or notification. Params stay
// raw until the handler for the method decodes them into its own type.
type requestMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// responseMessage answers a request. A nil Result is sent as null, which is
// what the protocol expects for "nothing found".
type responseMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  interface{}     `json:"result"`
}

// decodeParams unmarshals the params of msg into v and reports whether that
// worked. A message without params counts as a failure.
func decodeParams(msg requestMessage, v interface{}) bool {
	if len(msg.Params) == 0 {
		return false
	}
	return json.Unmarshal(msg.Params, v) == nil
}

type TextDocumentIdentifier struct {
	URI string `json:"uri"`
}

type TextDocumentItem struct {
	URI  string `json:"uri"`
	Text string `json:"text"`
}

type TextDocumentPositionParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Position     Position               `json:"position"`
}

type ReferenceParams struct {
	TextDocumentPositionParams
	Context struct {
		// A pointer, because a missing value means true here.
		IncludeDeclaration *bool `json:"includeDeclaration"`
	} `json:"context"`
}

type DidOpenTextDocumentParams struct {
	TextDocument TextDocumentItem `json:"textDocument"`
}

type DidChangeTextDocumentParams struct {
	TextDocument   TextDocumentIdentifier `json:"textDocument"`
	ContentChanges []struct {
		Text string `json:"text"`
	} `json:"contentChanges"`
}

type DidCloseTextDocumentParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
}

type DidChangeWatchedFilesParams struct {
	Changes []struct {
		URI  string `json:"uri"`
		Type int    `json:"type"` // 1 created, 2 changed, 3 deleted
	} `json:"changes"`
}

type TextDocumentParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
}
