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
	var params InitializeParams
	if decodeParams(msg, &params) {
		initWorkspace(params)
	}
	respond(writer, msg.ID, initializeResult())
}

// initializeResult lists what the server can do.
func initializeResult() InitializeResult {
	capabilities := ServerCapabilities{
		TextDocumentSync: TextDocumentSyncOptions{OpenClose: true, Change: 1},
		HoverProvider:    true,
		CompletionProvider: CompletionOptions{
			ResolveProvider:   false,
			TriggerCharacters: []string{" ", ".", "$", "#"},
		},
		DefinitionProvider:              true,
		ReferencesProvider:              true,
		DocumentSymbolProvider:          true,
		DocumentFormattingProvider:      true,
		DocumentRangeFormattingProvider: true,
	}
	capabilities.SemanticTokensProvider.Legend.TokenTypes = []string{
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
	}
	capabilities.SemanticTokensProvider.Legend.TokenModifiers = []string{"declaration", "readonly"}
	capabilities.SemanticTokensProvider.Full = true
	capabilities.Workspace.WorkspaceFolders.Supported = true

	return InitializeResult{
		Capabilities: capabilities,
		ServerInfo:   ServerInfo{Name: "kickass_ls", Version: serverVersion},
	}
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
	var result *Hover
	if decodeParams(msg, &params) {
		position := positionFromClient(params.TextDocument.URI, params.Position)
		result = hover(params.TextDocument.URI, position.Line, position.Character)
	}
	respond(writer, msg.ID, result)
}

// hover describes the word under the cursor: a mnemonic, a directive, a
// built-in function or constant, a C64 address, or a symbol of the document,
// in that order. It returns nil when there is nothing to say.
func hover(uri string, lineNum, charNum int) *Hover {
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

	markdown := func(value string) *Hover {
		return &Hover{Contents: MarkupContent{Kind: "markdown", Value: value}}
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
	scopeAtCursor := symbolTree.scopeAt(uri, Position{Line: lineNum, Character: charNum})
	symbol, found := scopeAtCursor.findUsed(lineContent, charNum, word)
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
	completionItems := []CompletionItem{}

	var params TextDocumentPositionParams
	if decodeParams(msg, &params) {
		uri := params.TextDocument.URI
		position := positionFromClient(uri, params.Position)
		lineNum, charNum := position.Line, position.Character

		documentStore.RLock()
		text, docFound := documentStore.documents[uri]
		documentStore.RUnlock()

		symbolStore.RLock()
		symbolTree, treeFound := symbolStore.trees[uri]
		symbolStore.RUnlock()

		if docFound && treeFound {
			lines := strings.Split(text, "\n")
			if lineNum < len(lines) && !insideComment(lines, lineNum, charNum) {
				code, _ := blankComments(text, false)
				lineContent := strings.Split(code, "\n")[lineNum]
				contextType, wordToComplete := getCompletionContext(lineContent, charNum)
				log.Debug("Completion context: contextType=%v, wordToComplete='%s'", contextType, wordToComplete)
				completionItems = generateCompletions(symbolTree, lineNum, contextType, wordToComplete, lineContent, charNum, code)
				for _, item := range completionItems {
					if item.TextEdit != nil {
						item.TextEdit.Range.Start = positionToClient(lines, item.TextEdit.Range.Start)
						item.TextEdit.Range.End = positionToClient(lines, item.TextEdit.Range.End)
					}
				}
			}
		}
	}

	respond(writer, msg.ID, CompletionList{IsIncomplete: false, Items: completionItems})
}

// insideComment tells whether a position lies inside a comment, which may have
// been opened on an earlier line.
func insideComment(lines []string, lineNum, charNum int) bool {
	line := lines[lineNum]
	end := min(charNum, len(line))
	if end > 0 && end < len(line) && line[end-1] == '/' && (line[end] == '/' || line[end] == '*') {
		end++ // between the two characters that open the comment
	}
	before := strings.Join(lines[:lineNum], "\n") + "\n" + line[:end]
	_, inside := blankComments(before, false)
	return inside
}

func handleDefinition(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling textDocument/definition request.")
	var params TextDocumentPositionParams
	var result interface{}
	if decodeParams(msg, &params) {
		uri, position := params.TextDocument.URI, positionFromClient(params.TextDocument.URI, params.Position)
		lineNum, charNum := position.Line, position.Character
		log.Debug("GotoDefinition: uri=%s, line=%d, char=%d", uri, lineNum, charNum)
		result = handleGotoDefinition(uri, lineNum, charNum)
		switch target := result.(type) {
		case Location:
			target.Range = clientRanges{}.convert(target.URI, target.Range)
			result = target
		case []Location:
			result = clientRanges{}.locations(target)
		}
		log.Debug("GotoDefinition: responseResult=%+v", result)
	}
	respond(writer, msg.ID, result)
}

func handleReferences(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling textDocument/references request.")
	var params ReferenceParams
	var result []Location
	if decodeParams(msg, &params) {
		includeDeclaration := true
		if params.Context.IncludeDeclaration != nil {
			includeDeclaration = *params.Context.IncludeDeclaration
		}
		position := positionFromClient(params.TextDocument.URI, params.Position)
		result = references(params.TextDocument.URI, position.Line, position.Character, includeDeclaration)
		result = clientRanges{}.locations(result)
	}
	respond(writer, msg.ID, result)
}

// references finds the uses of the symbol under the cursor across the
// translation unit. It returns nil when the cursor is not on a known symbol.
func references(uri string, lineNum, charNum int, includeDeclaration bool) []Location {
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
	symbol, found := symbolTree.scopeAt(uri, Position{Line: lineNum, Character: charNum}).findUsed(lines[lineNum], charNum, normalizedWord)
	if !found {
		log.Debug("Regular symbol '%s' not found for references", token)
		return nil
	}
	// Find all references to this symbol
	refs := referencesInUnit(symbolTree, symbol, uri, text)
	log.Debug("Found %d references for regular symbol '%s'", len(refs), token)

	if includeDeclaration || len(refs) == 0 {
		return refs
	}
	// Filter out the declaration. Across files the same line and column can
	// belong to a different document, so the URI has to match too.
	filtered := []Location{}
	declarationURI := definitionURI(symbol, uri)
	for _, ref := range refs {
		if ref.URI != declarationURI ||
			ref.Range.Start.Line != symbol.Position.Line ||
			ref.Range.Start.Character != symbol.Position.Character {
			filtered = append(filtered, ref)
		}
	}
	return filtered
}

// multiLabelReferences finds the definitions and uses of a multi label such as
// !loop in the document. It returns nil when the label is not known.
func multiLabelReferences(uri, token string, lines []string) []Location {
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
	locations := []Location{}
	code, _ := blankComments(strings.Join(lines, "\n"), true)
	for lineIdx, line := range strings.Split(code, "\n") {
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
				locations = append(locations, Location{
					URI: uri,
					Range: Range{
						Start: Position{Line: lineIdx, Character: actualIndex},
						End:   Position{Line: lineIdx, Character: actualIndex + len(pattern)},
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
		result = SemanticTokens{Data: generateSemanticTokens(uri, text)}
	}
	respond(writer, msg.ID, result)
}

func handleFormatting(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling textDocument/formatting request.")
	var params DocumentFormattingParams
	if !decodeParams(msg, &params) {
		return
	}
	respond(writer, msg.ID, handleDocumentFormatting(params))
}

func handleRangeFormattingRequest(msg requestMessage, writer *bufio.Writer) {
	log.Debug("Handling textDocument/rangeFormatting request.")
	var params DocumentRangeFormattingParams
	if !decodeParams(msg, &params) {
		return
	}
	respond(writer, msg.ID, handleRangeFormatting(params))
}
