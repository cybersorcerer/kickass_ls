package lsp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"c64.nvim/internal/log"
)

// handlerFunc handles one LSP method. Requests answer through respond,
// notifications answer nothing.
type handlerFunc func(msg requestMessage, writer *bufio.Writer)

// handlers maps each supported method to its handler. A method missing here is
// logged and ignored.
var handlers = map[string]handlerFunc{
	"initialize":                       handleInitialize,
	"initialized":                      handleInitialized,
	"shutdown":                         handleShutdown,
	"exit":                             handleExit,
	"workspace/didChangeConfiguration": handleDidChangeConfiguration,
	"workspace/didChangeWatchedFiles":  handleDidChangeWatchedFiles,
	"textDocument/didOpen":             handleDidOpen,
	"textDocument/didChange":           handleDidChange,
	"textDocument/didClose":            handleDidClose,
	"textDocument/hover":               handleHover,
	"textDocument/completion":          handleCompletion,
	"textDocument/definition":          handleDefinition,
	"textDocument/references":          handleReferences,
	"textDocument/documentSymbol":      handleDocumentSymbol,
	"textDocument/semanticTokens/full": handleSemanticTokens,
	"textDocument/formatting":          handleFormatting,
	"textDocument/rangeFormatting":     handleRangeFormattingRequest,
}

// respond sends the result of a request. A response that cannot be encoded is
// dropped; one bad request must not end the session.
func respond(writer *bufio.Writer, id json.RawMessage, result interface{}) {
	response, err := json.Marshal(responseMessage{JSONRPC: "2.0", ID: id, Result: result})
	if err != nil {
		log.Error("Failed to marshal response: %v", err)
		return
	}
	writeResponse(writer, response)
}

func handleInitialize(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling initialize request.")
	var params map[string]interface{}
	if decodeParams(msg, &params) {
		initWorkspace(params)
	}
	respond(writer, msg.ID, map[string]interface{}{
		"capabilities": map[string]interface{}{
			"textDocumentSync": map[string]interface{}{
				"openClose": true,
				"change":    float64(1), // Full sync
			},
			"hoverProvider": true,
			"completionProvider": map[string]interface{}{
				"resolveProvider":   false,
				"triggerCharacters": []string{" ", ".", "$", "#"},
			},
			"definitionProvider":              true,
			"referencesProvider":              true,
			"documentSymbolProvider":          true,
			"documentFormattingProvider":      true,
			"documentRangeFormattingProvider": true,
			"semanticTokensProvider": map[string]interface{}{
				"legend": map[string]interface{}{
					"tokenTypes": []string{
						"keyword",       // 0
						"variable",      // 1
						"function",      // 2
						"macro",         // 3
						"pseudocommand", // 4
						"number",        // 5
						"comment",       // 6
						"string",        // 7
						"operator",      // 8
						"mnemonic",      // 9
						"directive",     // 10
						"preprocessor",  // 11
						"label",         // 12
					},
					"tokenModifiers": []string{
						"declaration", "readonly",
					},
				},
				"full": true,
			},
			"workspace": map[string]interface{}{
				"workspaceFolders": map[string]interface{}{
					"supported": true,
				},
			},
		},
		"serverInfo": map[string]interface{}{
			"name":    "kickass_ls",
			"version": serverVersion,
		},
	})
}

func handleInitialized(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling initialized notification.")
}

func handleShutdown(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling shutdown request.")
	respond(writer, msg.ID, nil)
}

func handleExit(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling exit notification.")
	os.Exit(0)
}

func handleDidChangeConfiguration(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling workspace/didChangeConfiguration notification.")
	var params struct {
		Settings map[string]interface{} `json:"settings"`
	}
	if !decodeParams(msg, &params) || params.Settings == nil {
		return
	}
	// Look for our specific LSP settings
	lspSettings, ok := params.Settings["kickass_ls"].(map[string]interface{})
	if !ok {
		log.Debug("No kickass_ls settings found in configuration update")
		return
	}

	log.Debug("Updating LSP configuration")
	UpdateLSPConfig(lspSettings)

	// Initialize ProcessorContext if context-aware lexer is now enabled and not yet loaded
	if IsContextAwareLexerEnabled() && GetProcessorContext() == nil {
		homeDir, err := os.UserHomeDir()
		if err == nil {
			configDir := filepath.Join(homeDir, ".config", "kickass_ls")
			err = InitializeProcessorContext(configDir)
			if err != nil {
				log.Error("Failed to initialize ProcessorContext: %v", err)
			} else {
				log.Info("Successfully initialized ProcessorContext after config update")
			}
		}
	}

	// Re-analyze all open documents with new configuration
	documentStore.RLock()
	for uri := range documentStore.documents {
		submitAnalysisJob(uri, writer, false)
	}
	documentStore.RUnlock()

	log.Info("Configuration updated and documents re-analyzed")
}

func handleDidChangeWatchedFiles(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling workspace/didChangeWatchedFiles notification.")
	var params DidChangeWatchedFilesParams
	if !decodeParams(msg, &params) || params.Changes == nil {
		return
	}

	touched := []string{}
	for _, change := range params.Changes {
		if change.Type == 3 {
			workspace.Forget(change.URI)
		} else {
			workspace.Invalidate(change.URI)
			workspace.Load(change.URI)
		}
		touched = append(touched, change.URI)
	}

	// Re-analyse the open documents whose unit may have changed.
	documentStore.RLock()
	open := make([]string, 0, len(documentStore.documents))
	for openURI := range documentStore.documents {
		open = append(open, openURI)
	}
	documentStore.RUnlock()

	for _, openURI := range open {
		byDocument, _ := analyzeUnit(openURI)
		for member, diagnostics := range byDocument {
			publishDiagnostics(writer, member, diagnostics)
		}
	}
	log.Info("Watched files changed: %d, reanalysed %d open documents", len(touched), len(open))
}

func handleDidOpen(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling textDocument/didOpen notification.")
	var params DidOpenTextDocumentParams
	if !decodeParams(msg, &params) {
		return
	}
	uri := params.TextDocument.URI
	documentStore.Lock()
	documentStore.documents[uri] = params.TextDocument.Text
	documentStore.Unlock()
	log.Info("Stored document %s", uri)

	submitAnalysisJob(uri, writer, true)
}

func handleDidChange(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling textDocument/didChange notification.")
	var params DidChangeTextDocumentParams
	if !decodeParams(msg, &params) || len(params.ContentChanges) == 0 {
		return
	}
	// Full sync: the first change carries the whole text.
	uri := params.TextDocument.URI
	documentStore.Lock()
	documentStore.documents[uri] = params.ContentChanges[0].Text
	documentStore.Unlock()
	log.Info("Updated document %s", uri)

	submitAnalysisJob(uri, writer, false)
}

func handleDidClose(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling textDocument/didClose notification.")
	var params DidCloseTextDocumentParams
	if !decodeParams(msg, &params) {
		return
	}
	uri := params.TextDocument.URI
	documentStore.Lock()
	delete(documentStore.documents, uri)
	documentStore.Unlock()

	symbolStore.Lock()
	delete(symbolStore.trees, uri)
	symbolStore.Unlock()

	log.Info("Removed document %s from stores.", uri)

	publishDiagnostics(writer, uri, []Diagnostic{}) // Clear diagnostics
}

func handleHover(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling textDocument/hover request.")
	var params TextDocumentPositionParams
	var result interface{}
	if decodeParams(msg, &params) {
		result = hover(params.TextDocument.URI, params.Position.Line, params.Position.Character)
	}
	respond(writer, msg.ID, result)
}

// hover describes the word under the cursor: a mnemonic, a directive, a
// built-in function or constant, a C64 address, or a symbol of the document,
// in that order. It returns nil when there is nothing to say.
func hover(uri string, lineNum, charNum int) interface{} {
	documentStore.RLock()
	text, docFound := documentStore.documents[uri]
	documentStore.RUnlock()

	symbolStore.RLock()
	symbolTree, treeFound := symbolStore.trees[uri]
	symbolStore.RUnlock()

	if !docFound || !treeFound {
		return nil
	}
	lines := strings.Split(text, "\n")
	if lineNum >= len(lines) {
		return nil
	}
	lineContent := lines[lineNum]
	word := getWordAtPosition(lineContent, charNum)
	log.Debug("Hovering over: %s", word)

	// Also try to extract memory address (priority over regular words)
	if memoryAddr := getMemoryAddressAtPosition(lineContent, charNum); memoryAddr != "" {
		log.Debug("Memory address found: %s", memoryAddr)
		word = memoryAddr // Use memory address instead of regular word
	}

	markdown := func(value string) interface{} {
		return map[string]interface{}{
			"contents": map[string]interface{}{
				"kind":  "markdown",
				"value": value,
			},
		}
	}

	if description := getOpcodeDescription(strings.ToUpper(word)); description != "" {
		return markdown(description)
	}
	if description := getDirectiveDescription(strings.ToLower(word)); description != "" {
		return markdown(description)
	}
	if description := getBuiltinFunctionDescription(word); description != "" {
		return markdown(description)
	}
	if description := getBuiltinConstantDescription(word); description != "" {
		return markdown(description)
	}
	if description := getMemoryAddressDescription(word); description != "" {
		return markdown(description)
	}

	// Resolve from the innermost scope covering the cursor: FindSymbol walks up
	// to the parents, so starting at the root never sees anything local to a
	// namespace or a function body.
	scopeAtCursor := symbolTree.findInnermostScope(lineNum)
	symbol, found := scopeAtCursor.FindSymbol(normalizeLabel(word))
	if !found {
		return nil
	}
	if symbol.Signature != "" {
		return markdown(fmt.Sprintf("(%s) **%s**", symbol.Kind.String(), symbol.Signature))
	}
	if symbol.Value != "" {
		return markdown(fmt.Sprintf("(%s) **%s** = `%s`", symbol.Kind.String(), symbol.Name, symbol.Value))
	}
	return markdown(fmt.Sprintf("(%s) **%s**", symbol.Kind.String(), symbol.Name))
}

func handleCompletion(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling textDocument/completion request.")
	completionItems := make([]map[string]interface{}, 0)

	var params TextDocumentPositionParams
	if decodeParams(msg, &params) {
		uri := params.TextDocument.URI
		lineNum, charNum := params.Position.Line, params.Position.Character

		documentStore.RLock()
		text, docFound := documentStore.documents[uri]
		documentStore.RUnlock()

		symbolStore.RLock()
		symbolTree, treeFound := symbolStore.trees[uri]
		symbolStore.RUnlock()

		if docFound && treeFound {
			lines := strings.Split(text, "\n")
			if lineNum < len(lines) {
				lineContent := lines[lineNum]
				contextType, wordToComplete := getCompletionContext(lineContent, charNum)
				log.Debug("Completion context: contextType=%v, wordToComplete='%s'", contextType, wordToComplete)
				completionItems = generateCompletions(symbolTree, lineNum, contextType, wordToComplete, lineContent, charNum, text)
			}
		}
	}

	respond(writer, msg.ID, map[string]interface{}{
		"isIncomplete": false,
		"items":        completionItems,
	})
}

func handleDefinition(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling textDocument/definition request.")
	var params TextDocumentPositionParams
	var result interface{}
	if decodeParams(msg, &params) {
		uri, lineNum, charNum := params.TextDocument.URI, params.Position.Line, params.Position.Character
		log.Debug("GotoDefinition: uri=%s, line=%d, char=%d", uri, lineNum, charNum)
		result = handleGotoDefinition(uri, lineNum, charNum)
		log.Debug("GotoDefinition: responseResult=%+v", result)
	}
	respond(writer, msg.ID, result)
}

func handleReferences(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling textDocument/references request.")
	var params ReferenceParams
	var result interface{}
	if decodeParams(msg, &params) {
		includeDeclaration := true
		if params.Context.IncludeDeclaration != nil {
			includeDeclaration = *params.Context.IncludeDeclaration
		}
		result = references(params.TextDocument.URI, params.Position.Line, params.Position.Character, includeDeclaration)
	}
	respond(writer, msg.ID, result)
}

// references finds the uses of the symbol under the cursor across the
// translation unit. It returns nil when the cursor is not on a known symbol.
func references(uri string, lineNum, charNum int, includeDeclaration bool) interface{} {
	documentStore.RLock()
	text, docFound := documentStore.documents[uri]
	documentStore.RUnlock()

	if !docFound {
		return nil
	}
	lines := strings.Split(text, "\n")
	if lineNum >= len(lines) {
		return nil
	}
	lineContent := lines[lineNum]
	// Use getTokenAtPosition to handle multi-labels (e.g., !loop-, !skip+)
	token := getTokenAtPosition(lineContent, charNum)
	log.Debug("textDocument/references: token='%s' at line=%d char=%d", token, lineNum, charNum)

	if token == "" {
		return nil
	}
	if strings.HasPrefix(token, "!") {
		return multiLabelReferences(uri, token, lines)
	}

	// Regular symbol (not a multi-label)
	symbolStore.RLock()
	symbolTree, treeFound := symbolStore.trees[uri]
	symbolStore.RUnlock()

	if !treeFound {
		return nil
	}
	normalizedWord := normalizeLabel(token)
	log.Debug("textDocument/references: Regular symbol, normalizedWord='%s'", normalizedWord)

	// First check if the symbol exists
	symbol, found := symbolTree.FindSymbol(normalizedWord)
	if !found {
		log.Debug("Regular symbol '%s' not found for references", token)
		return nil
	}
	// Find all references to this symbol
	refs := referencesInUnit(symbolTree, normalizedWord, uri, text)
	log.Debug("Found %d references for regular symbol '%s'", len(refs), token)

	if includeDeclaration || len(refs) == 0 {
		return refs
	}
	// Filter out the declaration
	filteredReferences := []map[string]interface{}{}
	declarationURI := definitionURI(symbol, uri)
	for _, ref := range refs {
		if refRange, ok := ref["range"].(map[string]interface{}); ok {
			if start, ok := refRange["start"].(map[string]interface{}); ok {
				if refLine, ok := start["line"].(float64); ok {
					if refChar, ok := start["character"].(float64); ok {
						// Across files the same line and column can belong to a
						// different document, so the URI has to match too.
						refURI, _ := ref["uri"].(string)
						if refURI != declarationURI ||
							int(refLine) != symbol.Position.Line ||
							int(refChar) != symbol.Position.Character {
							filteredReferences = append(filteredReferences, ref)
						}
					}
				}
			}
		}
	}
	return filteredReferences
}

// multiLabelReferences finds the definitions and uses of a multi label such as
// !loop in the document. It returns nil when the label is not known.
func multiLabelReferences(uri, token string, lines []string) interface{} {
	// Multi-label: strip the direction suffix to get the base name
	labelName := strings.TrimPrefix(token, "!")
	labelName = strings.TrimSuffix(labelName, "+")
	labelName = strings.TrimSuffix(labelName, "-")
	labelName = strings.TrimSuffix(labelName, ":")

	log.Debug("textDocument/references: Multi-label detected, labelName='%s'", labelName)

	// Get analysis context for this URI
	symbolStore.RLock()
	analysisContext, hasContext := symbolStore.contexts[uri]
	symbolStore.RUnlock()

	if !hasContext {
		log.Debug("textDocument/references: No analysis context for URI %s", uri)
		return nil
	}
	instances, found := analysisContext.getAllMultiLabelInstances(normalizeLabel(labelName))
	if !found {
		log.Debug("textDocument/references: Multi-label '%s' not found in analysis context", labelName)
		return nil
	}
	log.Debug("textDocument/references: Found %d instances of multi-label '%s'", len(instances), labelName)

	// Search for all references in the document
	locations := []map[string]interface{}{}
	for lineIdx, line := range lines {
		searchPatterns := []string{
			"!" + labelName + "+", // Forward reference
			"!" + labelName + "-", // Backward reference
			"!" + labelName + ":", // Definition
		}

		for _, pattern := range searchPatterns {
			searchIndex := 0
			for {
				index := strings.Index(line[searchIndex:], pattern)
				if index == -1 {
					break
				}

				actualIndex := searchIndex + index
				locations = append(locations, map[string]interface{}{
					"uri": uri,
					"range": map[string]interface{}{
						"start": map[string]interface{}{
							"line":      lineIdx,
							"character": actualIndex,
						},
						"end": map[string]interface{}{
							"line":      lineIdx,
							"character": actualIndex + len(pattern),
						},
					},
				})

				searchIndex = actualIndex + 1
			}
		}
	}

	log.Debug("textDocument/references: Found %d total references for multi-label '%s'", len(locations), labelName)
	return locations
}

func handleDocumentSymbol(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling textDocument/documentSymbol request.")
	var params TextDocumentParams
	var result interface{}
	if decodeParams(msg, &params) {
		result = generateDocumentSymbols(params.TextDocument.URI)
	}
	respond(writer, msg.ID, result)
}

func handleSemanticTokens(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling textDocument/semanticTokens/full request.")
	var params TextDocumentParams
	var result interface{}
	if decodeParams(msg, &params) {
		uri := params.TextDocument.URI
		documentStore.RLock()
		text := documentStore.documents[uri]
		documentStore.RUnlock()
		result = map[string]interface{}{"data": generateSemanticTokens(uri, text)}
	}
	respond(writer, msg.ID, result)
}

func handleFormatting(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling textDocument/formatting request.")
	var params map[string]interface{}
	if !decodeParams(msg, &params) {
		return
	}
	respond(writer, msg.ID, handleDocumentFormatting(params))
}

func handleRangeFormattingRequest(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling textDocument/rangeFormatting request.")
	var params map[string]interface{}
	if !decodeParams(msg, &params) {
		return
	}
	respond(writer, msg.ID, handleRangeFormatting(params))
}
