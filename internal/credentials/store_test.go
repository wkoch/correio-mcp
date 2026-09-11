package credentials

import (
	"errors"
	"testing"
)

type fakeBackend struct {
	values map[string][]byte
	status int32
	calls  int
}

func (f *fakeBackend) get(id string) ([]byte, int32) {
	f.calls++
	if f.status != 0 {
		return nil, f.status
	}
	v, ok := f.values[id]
	if !ok {
		return nil, -25300
	}
	return append([]byte(nil), v...), 0
}
func (f *fakeBackend) set(id string, v []byte) int32 {
	f.calls++
	if f.status != 0 {
		return f.status
	}
	f.values[id] = append([]byte(nil), v...)
	return 0
}
func (f *fakeBackend) remove(id string) int32 {
	f.calls++
	if f.status != 0 {
		return f.status
	}
	if _, ok := f.values[id]; !ok {
		return -25300
	}
	delete(f.values, id)
	return 0
}

func TestSecretLifecycleAndAccountIsolation(t *testing.T) {
	f := &fakeBackend{values: map[string][]byte{}}
	var s SecretStore = &keychainStore{backend: f}
	if _, err := s.Get("work"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	first := []byte("synthetic-first")
	if err := s.Set("work", first); err != nil {
		t.Fatal(err)
	}
	first[0] = 'X'
	if err := s.Set("personal", []byte("synthetic-other")); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("work", []byte("synthetic-updated")); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get("work")
	if err != nil || string(got) != "synthetic-updated" {
		t.Fatal("update failed")
	}
	got[0] = 'X'
	again, _ := s.Get("work")
	if string(again) != "synthetic-updated" {
		t.Fatal("returned secret aliases storage")
	}
	if err := s.Delete("work"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("work"); err != nil {
		t.Fatalf("delete must be idempotent: %v", err)
	}
	if _, err := s.Get("work"); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted secret remains")
	}
	other, err := s.Get("personal")
	if err != nil || string(other) != "synthetic-other" {
		t.Fatal("other account changed")
	}
}

func TestKeychainFailuresAreRecognizableAndRedacted(t *testing.T) {
	for _, tt := range []struct {
		status int32
		want   error
	}{
		{-25300, ErrNotFound}, {-25293, ErrAccessDenied}, {-25308, ErrInteractionRequired}, {-25291, ErrUnavailable}, {-128, ErrCanceled}, {-99999, ErrKeychain},
	} {
		t.Run(tt.want.Error(), func(t *testing.T) {
			f := &fakeBackend{status: tt.status}
			s := &keychainStore{backend: f}
			if secret, err := s.Get("work"); secret != nil || !errors.Is(err, tt.want) {
				t.Fatalf("get error: %v", err)
			}
			if err := s.Set("work", []byte("synthetic-secret")); !errors.Is(err, tt.want) {
				t.Fatalf("set error: %v", err)
			}
			err := s.Delete("work")
			if tt.status == -25300 {
				if err != nil {
					t.Fatal(err)
				}
			} else if !errors.Is(err, tt.want) {
				t.Fatalf("delete error: %v", err)
			}
		})
	}
}

func TestRejectInvalidInputBeforeAccessingKeychain(t *testing.T) {
	f := &fakeBackend{}
	s := &keychainStore{backend: f}
	for _, id := range []string{"", "../work", "work\x00other"} {
		if _, err := s.Get(id); err == nil {
			t.Fatal("get accepted invalid id")
		}
		if err := s.Set(id, []byte("synthetic")); err == nil {
			t.Fatal("set accepted invalid id")
		}
		if err := s.Delete(id); err == nil {
			t.Fatal("delete accepted invalid id")
		}
	}
	for _, secret := range [][]byte{nil, {}, make([]byte, MaxSecretBytes+1)} {
		if err := s.Set("work", secret); !errors.Is(err, ErrInvalidSecret) {
			t.Fatalf("invalid secret: %v", err)
		}
	}
	if f.calls != 0 {
		t.Fatal("invalid input reached native backend")
	}
}
