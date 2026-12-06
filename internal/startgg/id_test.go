package startgg

import (
	"encoding/json"
	"testing"
)

func TestIDAcceptsNumbersAndStrings(t *testing.T) {
	var v struct{ A, B, C ID }
	if err := json.Unmarshal([]byte(`{"A":11327,"B":"preview_5_1_0","C":null}`), &v); err != nil {
		t.Fatal(err)
	}
	if v.A != "11327" || v.B != "preview_5_1_0" || v.C != "" {
		t.Fatalf("got %+v", v)
	}
	if !v.B.IsPreview() || v.A.IsPreview() {
		t.Fatal("IsPreview wrong")
	}
	if n, ok := v.A.Int(); !ok || n != 11327 {
		t.Fatalf("Int()=%d,%v", n, ok)
	}
	out, _ := json.Marshal(v.A)
	if string(out) != `"11327"` {
		t.Fatalf("marshal %s", out)
	}
}
