package startgg

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
)

// ID is a start.gg object ID. The API returns most IDs as JSON numbers but
// some as strings (e.g. "preview_123_1_0" for sets in groups that have not
// started), so ID accepts both and always marshals as a string, which the
// API accepts for ID! arguments.
type ID string

func (id *ID) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch {
	case bytes.Equal(b, []byte("null")):
		*id = ""
	case len(b) > 0 && b[0] == '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*id = ID(s)
	default:
		var n json.Number
		if err := json.Unmarshal(b, &n); err != nil {
			return fmt.Errorf("startgg.ID: %w", err)
		}
		*id = ID(n.String())
	}
	return nil
}

func (id ID) MarshalJSON() ([]byte, error) { return json.Marshal(string(id)) }

// IsPreview reports whether this is a placeholder ID for a set that start.gg
// has not created yet (its phase group has not started).
func (id ID) IsPreview() bool { return len(id) > 8 && id[:8] == "preview_" }

// Int returns the numeric form of the ID, if it has one.
func (id ID) Int() (int64, bool) {
	n, err := strconv.ParseInt(string(id), 10, 64)
	return n, err == nil
}
