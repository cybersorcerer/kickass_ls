package lsp

import "strings"

// The protocol counts characters in UTF-16 code units, the server works with
// byte offsets into the line. Both agree only as long as a line is pure ASCII,
// so positions are converted where they enter and leave the server.

// utf16Units is the number of UTF-16 code units a character takes.
func utf16Units(r rune) int {
	if r > 0xFFFF {
		return 2
	}
	return 1
}

// byteToUTF16 converts a byte offset into line to UTF-16 code units. What lies
// beyond the end of the line is kept.
func byteToUTF16(line string, offset int) int {
	units := 0
	for i, r := range line {
		if i >= offset {
			return units
		}
		units += utf16Units(r)
	}
	return units + offset - len(line)
}

// utf16ToByte converts UTF-16 code units into a byte offset into line. What
// lies beyond the end of the line is kept.
func utf16ToByte(line string, character int) int {
	units := 0
	for i, r := range line {
		if units >= character {
			return i
		}
		units += utf16Units(r)
	}
	return len(line) + character - units
}

// positionFromClient returns the position with its character as a byte offset
// into the open document.
func positionFromClient(uri string, position Position) Position {
	documentStore.RLock()
	text := documentStore.documents[uri]
	documentStore.RUnlock()

	lines := strings.Split(text, "\n")
	if position.Line >= 0 && position.Line < len(lines) {
		position.Character = utf16ToByte(lines[position.Line], position.Character)
	}
	return position
}

// positionToClient is the reverse for a position in the given lines.
func positionToClient(lines []string, position Position) Position {
	if position.Line >= 0 && position.Line < len(lines) {
		position.Character = byteToUTF16(lines[position.Line], position.Character)
	}
	return position
}

// clientRanges converts ranges for the client. It keeps the lines of every
// document it has seen, because a result can span several files.
type clientRanges map[string][]string

func (c clientRanges) convert(uri string, r Range) Range {
	lines, known := c[uri]
	if !known {
		text, _ := documentSource{}.Read(uri)
		lines = strings.Split(text, "\n")
		c[uri] = lines
	}
	return Range{Start: positionToClient(lines, r.Start), End: positionToClient(lines, r.End)}
}

// locations converts the locations in place and returns them.
func (c clientRanges) locations(locations []Location) []Location {
	for i, location := range locations {
		locations[i].Range = c.convert(location.URI, location.Range)
	}
	return locations
}
