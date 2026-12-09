package lsp

import (
	"encoding/json"

	log "c64.nvim/internal/log"
)

// handleDocumentFormatting handles the textDocument/formatting LSP request. It
// returns nil when the document cannot be formatted, no edits when nothing
// changes, and otherwise one edit replacing the whole document.
func handleDocumentFormatting(params DocumentFormattingParams) []TextEdit {
	uri := params.TextDocument.URI

	// Get document content
	documentStore.RLock()
	content, exists := documentStore.documents[uri]
	documentStore.RUnlock()

	if !exists {
		log.Warn("Document not found for formatting: %s", uri)
		return nil
	}

	// Get current formatting config
	configMutex.RLock()
	formattingConfig := lspConfig.Formatting
	configMutex.RUnlock()

	// Format the document
	formattedText, err := FormatDocument(content, formattingConfig)
	if err != nil {
		log.Error("Failed to format document %s: %v", uri, err)
		return nil
	}

	if formattedText == content {
		log.Debug("No formatting changes needed for %s", uri)
		return []TextEdit{}
	}

	log.Debug("Formatting applied to %s: %d lines", uri, countLines(content))
	return []TextEdit{replaceDocument(content, formattedText)}
}

// handleRangeFormatting handles the textDocument/rangeFormatting LSP request
func handleRangeFormatting(params DocumentRangeFormattingParams) []TextEdit {
	uri := params.TextDocument.URI
	if params.Range == nil {
		log.Error("Invalid range in range formatting request")
		return nil
	}
	startLine := params.Range.Start.Line
	endLine := params.Range.End.Line

	// Get document content
	documentStore.RLock()
	content, exists := documentStore.documents[uri]
	documentStore.RUnlock()

	if !exists {
		log.Warn("Document not found for range formatting: %s", uri)
		return nil
	}

	// Get current formatting config
	configMutex.RLock()
	formattingConfig := lspConfig.Formatting
	configMutex.RUnlock()

	// Format the range
	formattedText, err := FormatRange(content, startLine, endLine, formattingConfig)
	if err != nil {
		log.Error("Failed to format range in document %s: %v", uri, err)
		return nil
	}

	if formattedText == content {
		log.Debug("No formatting changes needed for range in %s", uri)
		return []TextEdit{}
	}

	log.Debug("Range formatting applied to %s: lines %d-%d", uri, startLine, endLine)
	return []TextEdit{replaceDocument(content, formattedText)}
}

// replaceDocument is the edit that swaps the whole of content for newText.
func replaceDocument(content, newText string) TextEdit {
	return TextEdit{
		Range: Range{
			Start: Position{Line: 0, Character: 0},
			End:   Position{Line: countLines(content), Character: 0},
		},
		NewText: newText,
	}
}

// countLines counts the number of lines in a text string
func countLines(text string) int {
	count := 0
	for _, ch := range text {
		if ch == '\n' {
			count++
		}
	}
	return count
}

// formatDocumentResponse creates a properly formatted LSP response for formatting requests
func formatDocumentResponse(id interface{}, result []interface{}) []byte {
	response := map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	}
	responseBytes, err := json.Marshal(response)
	if err != nil {
		log.Error("Failed to marshal formatting response: %v", err)
		return nil
	}
	return responseBytes
}
