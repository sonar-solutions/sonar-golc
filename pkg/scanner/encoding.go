package scanner

import (
	"bufio"
	"encoding/binary"
	"io"
	"strings"
	"unicode/utf16"
)

// utf16BOMs are the byte order marks that open a UTF-16 file. SQL Server Management Studio
// and older Visual Studio versions write such files.
var utf16BOMs = map[string]binary.ByteOrder{
	"\xff\xfe": binary.LittleEndian,
	"\xfe\xff": binary.BigEndian,
}

// utf8BOM is the byte order mark some editors, Visual Studio among them, put in front of
// UTF-8 text.
const utf8BOM = "\xef\xbb\xbf"

// decodeText returns r as UTF-8 without a byte order mark.
//
// Read as bytes, every character of a UTF-16 file has a zero byte beside it, so no line is
// ever blank and no comment marker is ever found: the whole file counted as code. A UTF-8
// mark is not white space, so left in place it hides a comment that opens the file - in one
// .NET repository, the licence header of 92% of the C# files - and makes a notebook invalid
// JSON. Only the mark at the very start goes: anywhere else U+FEFF is content.
func decodeText(r io.Reader) (io.Reader, error) {
	reader := bufio.NewReader(r)

	// Peek returns what there is of a file too short to hold a mark. Any other error comes
	// back on the next read, where the caller handles it.
	if mark, _ := reader.Peek(len(utf8BOM)); string(mark) == utf8BOM {
		_, err := reader.Discard(len(utf8BOM))

		return reader, err
	}

	mark, _ := reader.Peek(2)
	order, ok := utf16BOMs[string(mark)]
	if !ok {
		return reader, nil
	}

	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	data = data[len(mark):]

	units := make([]uint16, len(data)/2)
	for i := range units {
		units[i] = order.Uint16(data[2*i:])
	}

	return strings.NewReader(string(utf16.Decode(units))), nil
}
