package mirror

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"time"

	"github.com/wkoch/correio-mcp/internal/mail"
)

// VerificationDiagnostic contains only the first divergent field and IMAP identity.
// Never include old/new header values or message content.
type VerificationDiagnostic struct {
	Field     string         `json:"field"`
	Reference mail.Reference `json:"reference"`
}

func (d *VerificationDiagnostic) Error() string { return ErrIncomplete.Error() }
func (d *VerificationDiagnostic) Unwrap() error { return ErrIncomplete }

// Dates compare instants across JSON round trips. Every other field retains its
// strict comparison, including unknown (nil) versus known-empty address lists.
func summaryDifference(a, b mail.MessageSummary) string {
	if !a.Date.Equal(b.Date) {
		return "date"
	}
	if !a.InternalDate.Equal(b.InternalDate) {
		return "internal_date"
	}
	a.Date, b.Date = time.Time{}, time.Time{}
	a.InternalDate, b.InternalDate = time.Time{}, time.Time{}
	av, bv := reflect.ValueOf(a), reflect.ValueOf(b)
	for i := 0; i < av.NumField(); i++ {
		if !reflect.DeepEqual(av.Field(i).Interface(), bv.Field(i).Interface()) {
			return strings.Split(av.Type().Field(i).Tag.Get("json"), ",")[0]
		}
	}
	return ""
}

// Private storage evidence hashes exact string bytes before JSON repairs UTF-8.
// Each field has its own digest so diagnostics never need header values.
type storedSummary struct {
	mail.MessageSummary
	TextEvidence map[string]string `json:"_text_evidence_v1"`
}

func textEvidence(m mail.MessageSummary) map[string]string {
	out := make(map[string]string)
	v := reflect.ValueOf(m)
	for i := 0; i < v.NumField(); i++ {
		var parts [][]byte
		var collect func(reflect.Value)
		collect = func(x reflect.Value) {
			switch x.Kind() {
			case reflect.String:
				parts = append(parts, []byte(x.String()))
			case reflect.Slice, reflect.Array:
				for j := 0; j < x.Len(); j++ {
					collect(x.Index(j))
				}
			case reflect.Struct:
				if x.Type() == reflect.TypeOf(time.Time{}) {
					return
				}
				for j := 0; j < x.NumField(); j++ {
					collect(x.Field(j))
				}
			}
		}
		collect(v.Field(i))
		if parts != nil {
			raw, _ := json.Marshal(parts) // []byte uses lossless base64.
			sum := sha256.Sum256(raw)
			out[strings.Split(v.Type().Field(i).Tag.Get("json"), ",")[0]] = hex.EncodeToString(sum[:])
		}
	}
	return out
}

func encodeSummary(m mail.MessageSummary) string {
	return encode(storedSummary{MessageSummary: m, TextEvidence: textEvidence(m)})
}

func storedSummaryDifference(raw string, current mail.MessageSummary) string {
	var prior storedSummary
	if json.Unmarshal([]byte(raw), &prior) != nil {
		return "stored_summary"
	}
	// Legacy JSON cannot prove which original bytes produced replacement runes.
	if prior.TextEvidence == nil {
		return "stored_summary_encoding"
	}
	evidence := textEvidence(current)
	v := reflect.TypeOf(current)
	for i := 0; i < v.NumField(); i++ {
		field := strings.Split(v.Field(i).Tag.Get("json"), ",")[0]
		if prior.TextEvidence[field] != evidence[field] {
			return field
		}
	}
	var normalized mail.MessageSummary
	if json.Unmarshal([]byte(encode(current)), &normalized) != nil {
		return "stored_summary"
	}
	return summaryDifference(prior.MessageSummary, normalized)
}
