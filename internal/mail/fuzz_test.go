package mail

import (
	"encoding/json"
	"testing"
)

func FuzzReference(f *testing.F) {
	f.Add("work", "INBOX", uint32(1), uint32(42))
	f.Add("", "\x00", uint32(0), uint32(0))
	f.Fuzz(func(t *testing.T, account, folder string, validity, uid uint32) {
		r := Reference{AccountID: account, Folder: folder, UIDValidity: validity, UID: uid}
		if r.Validate() != nil {
			return
		}
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		var decoded Reference
		if json.Unmarshal(b, &decoded) != nil || decoded != r || decoded.Validate() != nil {
			t.Fatal("reference identity lost in JSON")
		}
		r.UID = 0
		if r.Validate() == nil {
			t.Fatal("zero UID accepted")
		}
		r.UID, r.UIDValidity = uid, 0
		if r.Validate() == nil {
			t.Fatal("zero UIDVALIDITY accepted")
		}
	})
}
