package localruntime

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestWorkspaceReaderSelection(t *testing.T) {
	for _, test := range []struct {
		selection string
		expected  []string
		valid     bool
	}{
		{`{}`, []string{}, true},
		{`{"groups":["maintainers"],"principals":["ana","sam"]}`, []string{"ana", "kim", "sam"}, true},
		{`{"groups":["unknown"]}`, nil, false},
		{`{"principals":["ana","ana"]}`, nil, false},
		{`{"group":["maintainers"]}`, nil, false},
		{`null`, nil, false},
	} {
		var selection workspaceReaderSelection
		err := json.Unmarshal([]byte(test.selection), &selection)
		if err != nil {
			if test.valid {
				t.Errorf("decode %s: %v", test.selection, err)
			}
			continue
		}
		got, valid := selection.resolve(map[string][]string{"maintainers": {"kim", "sam"}})
		if valid != test.valid || valid && (got == nil || !slices.Equal(got, test.expected)) {
			t.Errorf("selection %s: got %v, valid=%t", test.selection, got, valid)
		}
	}
}
