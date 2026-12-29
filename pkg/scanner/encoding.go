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

// decodeText returns r as UTF-8. Read as bytes, every character of a UTF-16 file has a zero
// byte beside it, so no line is ever blank and no comment marker is ever found: the whole
// file counted as code. Any other file is passed through untouched.
func decodeText(r io.Reader) (io.Reader, error) {
	reader := bufio.NewReader(r)

	// A file too short to hold a byte order mark is not UTF-16. Any other error comes back
	// on the next read, where the caller handles it.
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
