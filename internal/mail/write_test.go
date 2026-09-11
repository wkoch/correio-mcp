package mail

import "testing"

func TestFlagChangeValidation(t *testing.T) {
	ref := Reference{AccountID: "test", Folder: "INBOX", UIDValidity: 7, UID: 2}
	valid := FlagChange{OperationID: "op-1", References: []Reference{ref}, Add: []string{"\\Seen"}, Remove: []string{"\\Flagged"}}
	if err := valid.Validate("test"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []FlagChange{
		{OperationID: "bad id", References: []Reference{ref}, Add: valid.Add},
		{OperationID: "op", References: []Reference{ref}},
		{OperationID: "op", Add: valid.Add},
		{OperationID: "op", References: []Reference{ref, ref}, Add: valid.Add},
		{OperationID: "op", References: []Reference{ref}, Add: valid.Add, Remove: valid.Add},
		{OperationID: "op", References: []Reference{ref}, Add: []string{"\\Seen", "\\Seen"}},
		{OperationID: "op", References: make([]Reference, 201), Add: valid.Add},
	} {
		if q.Validate("test") == nil {
			t.Fatalf("accepted %+v", q)
		}
	}
	if valid.Validate("other") == nil {
		t.Fatal("cross-account write accepted")
	}
}
