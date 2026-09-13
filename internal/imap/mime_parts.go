package imap

import (
	protocol "github.com/emersion/go-imap/v2"
	"github.com/wkoch/correio-mcp/internal/mail"
)

// Called only after contentStructure has validated depth and part count.
func mimeParts(tree protocol.BodyStructure) []mail.MIMEPart {
	out := []mail.MIMEPart{}
	var visit func(protocol.BodyStructure, []int, string)
	visit = func(n protocol.BodyStructure, path []int, parent string) {
		p := mail.MIMEPart{Part: partName(path), MediaType: n.MediaType(), ParentType: parent}
		switch b := n.(type) {
		case *protocol.BodyStructureMultiPart:
			if d := b.Disposition(); d != nil {
				p.Disposition = d.Value
			}
			out = append(out, p)
			for i, c := range b.Children {
				visit(c, append(append([]int{}, path...), i+1), b.MediaType())
			}
		case *protocol.BodyStructureSinglePart:
			if len(path) == 0 {
				p.Part = "1"
			}
			p.ContentID = b.ID
			if d := b.Disposition(); d != nil {
				p.Disposition = d.Value
			}
			out = append(out, p)
		}
	}
	visit(tree, nil, "")
	return out
}
