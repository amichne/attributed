package jsonlist_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/amichne/attributed/internal/jsonlist"
)

func TestListIsAlwaysAnArray(t *testing.T) {
	type document struct {
		Items jsonlist.List[string] `json:"items"`
	}
	for _, test := range []struct {
		name  string
		items []string
		want  string
	}{
		{"nil", nil, `{"items":[]}`},
		{"empty", []string{}, `{"items":[]}`},
		{"HTML stays readable", []string{"a < b && c"}, `{"items":["a < b && c"]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			var out bytes.Buffer
			encoder := json.NewEncoder(&out)
			encoder.SetEscapeHTML(false)
			if err := encoder.Encode(document{Items: test.items}); err != nil {
				t.Fatal(err)
			}
			if got := out.String(); got != test.want+"\n" {
				t.Fatalf("encoded %s, want %s", got, test.want)
			}
		})
	}
}
