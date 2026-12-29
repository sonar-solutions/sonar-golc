package scanner

import "testing"

func TestCountCobol(t *testing.T) {
	cases := []struct {
		name                  string
		source                string
		code, comments, blank int
	}{
		{"free format may start in column 1",
			"IDENTIFICATION DIVISION.\nPROGRAM-ID. A4.\n* note\n\nPROCEDURE DIVISION.\nEXIT.\nSTOP RUN.\n", 5, 1, 1},
		{"free format set by a directive", ">>SOURCE FORMAT IS FREE\n01 X PIC X.\nEXIT.\n", 3, 0, 0},
		{"a header in column 7 is still fixed format", "      DATA DIVISION.\n000100* note\n", 1, 1, 0},
		{"names starting with a skipped word are code",
			"       COPY-FILE.\n       EJECT-PAGE.\n       TITLE-LINE.\n       SKIP1-X.\n", 4, 0, 0},
		{"a dot inside a name does not end COPY", "           COPY \"A.CPY\"\n             SUPPRESS.\n           STOP RUN.\n", 1, 0, 0},
		{"accented characters are one column each", "éàüéàü* note\n", 0, 1, 0},
		{"Windows line ends and no final one", "000100 01 X PIC X.\r\n000200\r\n000300* note", 1, 1, 1},
		{"an empty file", "", 0, 0, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got scanResult
			countCobol(c.source, &got)
			if got.CodeLines != c.code || got.Comments != c.comments || got.BlankLines != c.blank {
				t.Errorf("code %d, comments %d, blank %d; want %d, %d, %d",
					got.CodeLines, got.Comments, got.BlankLines, c.code, c.comments, c.blank)
			}
		})
	}
}
