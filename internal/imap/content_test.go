package imap

import (
	"errors"
	protocol "github.com/emersion/go-imap/v2"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDecodeTextCorpus(t *testing.T) {
	for _, tc := range []struct {
		name, charset, encoding, raw, want string
		limit                              int
		truncated                          bool
		bad                                bool
	}{
		{"utf8", "utf-8", "8bit", "Olá mundo", "Olá mundo", 64, false, false},
		{"latin1", "iso-8859-1", "quoted-printable", "Ol=E1", "Olá", 64, false, false},
		{"base64", "utf-8", "base64", "T2zDoQ==", "Olá", 64, false, false},
		{"html data", "utf-8", "7bit", "<script>alert(1)</script>", "<script>alert(1)</script>", 64, false, false},
		{"boundary", "utf-8", "8bit", "Olá", "Ol", 3, true, false},
		{"exact", "utf-8", "8bit", "Olá", "Olá", 4, false, false},
		{"bad charset", "unknown-secret", "8bit", "private", "", 64, false, true},
		{"bad base64", "utf-8", "base64", "!!!!", "", 64, false, true},
		{"mislabeled quoted printable", "utf-8", "quoted-printable", "Ol=E1", "", 64, false, true},
		{"bad utf8", "utf-8", "8bit", "\xff", "", 64, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, truncated, err := decodeText([]byte(tc.raw), tc.charset, tc.encoding, tc.limit, false)
			if tc.bad {
				if !errors.Is(err, ErrMIME) || strings.Contains(err.Error(), "private") {
					t.Fatalf("error: %v", err)
				}
				return
			}
			if err != nil || got != tc.want || truncated != tc.truncated || !utf8.ValidString(got) {
				t.Fatalf("%q %v %v", got, truncated, err)
			}
		})
	}
}

func TestContentStructurePrefersPlainAndSkipsAttachments(t *testing.T) {
	html := &protocol.BodyStructureSinglePart{Type: "text", Subtype: "html", Size: 12}
	plain := &protocol.BodyStructureSinglePart{Type: "text", Subtype: "plain", Size: 8}
	attachment := &protocol.BodyStructureSinglePart{Type: "text", Subtype: "plain", Size: 1 << 30, Extended: &protocol.BodyStructureSinglePartExt{Disposition: &protocol.BodyStructureDisposition{Value: "attachment", Params: map[string]string{"filename": "large.txt"}}}}
	tree := &protocol.BodyStructureMultiPart{Subtype: "mixed", Children: []protocol.BodyStructure{attachment, &protocol.BodyStructureMultiPart{Subtype: "alternative", Children: []protocol.BodyStructure{html, plain}}}}
	selected, attachments, err := contentStructure(tree)
	if err != nil || selected == nil || selected.path[0] != 2 || selected.path[1] != 2 || len(attachments) != 1 || attachments[0].Filename != "large.txt" || attachments[0].EncodedBytes != 1<<30 {
		t.Fatalf("%+v %+v %v", selected, attachments, err)
	}
	if _, _, err := contentStructure(nil); !errors.Is(err, ErrMIME) {
		t.Fatal(err)
	}
	deep := protocol.BodyStructure(plain)
	for i := 0; i < 40; i++ {
		deep = &protocol.BodyStructureMultiPart{Children: []protocol.BodyStructure{deep}}
	}
	if _, _, err := contentStructure(deep); !errors.Is(err, ErrReadLimit) {
		t.Fatal(err)
	}
}

func TestDecodeEncodedPrefixes(t *testing.T) {
	for _, tc := range []struct{ encoding, raw, want string }{
		{"base64", "T2zDoQ==Y", "Olá"},
		{"quoted-printable", "Ol=C3=A1=", "Olá"},
		{"8bit", "Ol\xc3", "Ol"},
	} {
		got, truncated, err := decodeText([]byte(tc.raw), "utf-8", tc.encoding, 64, true)
		if err != nil || !truncated || got != tc.want {
			t.Fatalf("%q %v %v", got, truncated, err)
		}
	}
	if _, _, err := decodeText([]byte("!!!!AAAA"), "utf-8", "base64", 64, true); !errors.Is(err, ErrMIME) {
		t.Fatal(err)
	}
}
