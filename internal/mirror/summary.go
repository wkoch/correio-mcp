package mirror

import (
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
