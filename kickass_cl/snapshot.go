package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf16"
)

// snapshotEntry is one request and the server's answer to it.
type snapshotEntry struct {
	File   string `json:"file"`
	Method string `json:"method"`
	Line   int    `json:"line"`
	Char   int    `json:"char"`
	Result string `json:"result"`
}

// snapshotInlineLimit is the longest answer stored verbatim. Longer answers,
// mostly completion lists, are stored as a hash to keep the file small; a
// mismatch still names the file, method and position to look at.
const snapshotInlineLimit = 1024

// runSnapshot opens every .asm file below rootPath, sends the same requests
// at every token start of every line, and writes the answers to outPath. Two
// snapshots of the same files taken with different server builds are equal
// exactly when the server answered every request the same way.
func runSnapshot(serverPath string, serverArgs []string, rootPath, outPath string) error {
	root, err := filepath.Abs(rootPath)
	if err != nil {
		return err
	}

	var files []string
	err = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(path, ".asm") {
			files = append(files, path)
		}
		return err
	})
	if err != nil {
		return err
	}
	sort.Strings(files)

	client := NewLSPClient(serverPath, serverArgs...)
	if err := client.Start(); err != nil {
		return err
	}
	defer client.Stop()
	if _, err := client.Initialize(root); err != nil {
		return err
	}

	var entries []snapshotEntry
	record := func(file, method string, line, char int, result interface{}) {
		data, _ := json.Marshal(canonical(normalize(result)))
		text := string(data)
		if len(text) > snapshotInlineLimit {
			text = fmt.Sprintf("sha256:%x len:%d", sha256.Sum256(data), len(data))
		}
		rel, _ := filepath.Rel(root, file)
		entries = append(entries, snapshotEntry{File: rel, Method: method, Line: line, Char: char, Result: text})
	}
	request := func(file, method string, line, char int, params interface{}) {
		resp, err := client.SendRequest(method, params)
		switch {
		case err != nil:
			record(file, method, line, char, "error: "+err.Error())
		case resp.Error != nil:
			record(file, method, line, char, "error: "+resp.Error.Message)
		default:
			record(file, method, line, char, resp.Result)
		}
	}
	diagnostics := func(file, uri, phase string) {
		record(file, "diagnostics/"+phase, 0, 0, client.WaitForDiagnostics(uri, 10*time.Second))
	}
	forgetDiagnostics := func(uri string) {
		client.diagMutex.Lock()
		delete(client.diagnostics, uri)
		client.diagMutex.Unlock()
	}

	record(root, "initialize", 0, 0, client.initializeResult)

	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		uri := "file://" + file
		doc := map[string]interface{}{"uri": uri}
		lines := strings.Split(string(content), "\n")

		forgetDiagnostics(uri)
		if err := client.OpenDocument(uri, "kickass", string(content)); err != nil {
			return err
		}
		diagnostics(file, uri, "open")

		request(file, "textDocument/documentSymbol", 0, 0, map[string]interface{}{"textDocument": doc})
		request(file, "textDocument/semanticTokens/full", 0, 0, map[string]interface{}{"textDocument": doc})
		formatting := map[string]interface{}{"tabSize": 4, "insertSpaces": true}
		request(file, "textDocument/formatting", 0, 0, map[string]interface{}{"textDocument": doc, "options": formatting})
		request(file, "textDocument/rangeFormatting", len(lines)/2, 0, map[string]interface{}{
			"textDocument": doc,
			"options":      formatting,
			"range": map[string]interface{}{
				"start": map[string]int{"line": len(lines) / 4, "character": 0},
				"end":   map[string]int{"line": len(lines) / 2, "character": 0},
			},
		})

		for line, text := range lines {
			for _, char := range tokenStarts(text) {
				pos := map[string]interface{}{"textDocument": doc, "position": map[string]int{"line": line, "character": char}}
				request(file, "textDocument/hover", line, char, pos)
				request(file, "textDocument/completion", line, char, pos)
				request(file, "textDocument/definition", line, char, pos)
				for _, includeDeclaration := range []bool{true, false} {
					request(file, "textDocument/references", line, char, map[string]interface{}{
						"textDocument": doc,
						"position":     map[string]int{"line": line, "character": char},
						"context":      map[string]bool{"includeDeclaration": includeDeclaration},
					})
				}
			}
		}

		forgetDiagnostics(uri)
		if err := client.ChangeDocument(uri, string(content)+"\n  lda #$00\n  jmp *\n"); err != nil {
			return err
		}
		diagnostics(file, uri, "change")

		forgetDiagnostics(uri)
		if err := client.CloseDocument(uri); err != nil {
			return err
		}
		diagnostics(file, uri, "close")
	}

	data, err := json.MarshalIndent(entries, "", " ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		return err
	}
	fmt.Printf("Snapshot of %d files, %d requests written to %s\n", len(files), len(entries), outPath)
	return nil
}

// normalize turns typed values such as []Diagnostic into the generic form
// canonical works on.
func normalize(v interface{}) interface{} {
	data, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out interface{}
	if json.Unmarshal(data, &out) != nil {
		return v
	}
	return out
}

// canonical sorts every array. The server builds completion items, document
// symbols and diagnostics from Go maps, so their order changes from run to
// run; only the content can be compared.
func canonical(v interface{}) interface{} {
	switch t := v.(type) {
	case map[string]interface{}:
		for k, child := range t {
			t[k] = canonical(child)
		}
		return t
	case []interface{}:
		keys := make([]string, len(t))
		for i, child := range t {
			t[i] = canonical(child)
			data, _ := json.Marshal(t[i])
			keys[i] = string(data)
		}
		sort.Sort(byKey{t, keys})
		return t
	}
	return v
}

// byKey sorts values by a parallel slice of keys.
type byKey struct {
	values []interface{}
	keys   []string
}

func (b byKey) Len() int           { return len(b.values) }
func (b byKey) Less(i, j int) bool { return b.keys[i] < b.keys[j] }
func (b byKey) Swap(i, j int) {
	b.values[i], b.values[j] = b.values[j], b.values[i]
	b.keys[i], b.keys[j] = b.keys[j], b.keys[i]
}

// tokenStarts returns the columns where a word or a single non blank
// character starts, plus the end of the line, in UTF-16 code units.
func tokenStarts(line string) []int {
	var starts []int
	inWord := false
	i := 0
	for _, r := range line {
		word := r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
		switch {
		case word && !inWord:
			starts = append(starts, i)
		case !word && r != ' ' && r != '\t' && r != '\r':
			starts = append(starts, i)
		}
		inWord = word
		i += len(utf16.Encode([]rune{r}))
	}
	return append(starts, i)
}
