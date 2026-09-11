package mail

import "testing"

func TestReferenceRequiresFullIdentity(t *testing.T) {
	good := Reference{AccountID: "work", Folder: "Projetos/Ação", UIDValidity: 42, UID: 7}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Reference){
		func(r *Reference) { r.AccountID = "" },
		func(r *Reference) { r.AccountID = "../work" },
		func(r *Reference) { r.Folder = "" },
		func(r *Reference) { r.Folder = "INBOX\r\n" },
		func(r *Reference) { r.UIDValidity = 0 },
		func(r *Reference) { r.UID = 0 },
	} {
		r := good
		change(&r)
		if r.Validate() == nil {
			t.Fatalf("accepted incomplete reference: %+v", r)
		}
	}
}

func TestReferencesDoNotCollideAcrossMailboxes(t *testing.T) {
	original := Reference{AccountID: "work", Folder: "INBOX", UIDValidity: 42, UID: 7}
	identities := map[Reference]bool{original: true}
	for _, change := range []func(*Reference){
		func(r *Reference) { r.AccountID = "personal" },
		func(r *Reference) { r.Folder = "Archive" },
		func(r *Reference) { r.UIDValidity = 43 },
		func(r *Reference) { r.UID = 8 },
	} {
		r := original
		change(&r)
		identities[r] = true
	}
	if len(identities) != 5 {
		t.Fatal("message identities collided")
	}
}
