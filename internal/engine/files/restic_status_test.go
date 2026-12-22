package files

import "testing"

func TestFractionCountsSkipped(t *testing.T) {
	st := Status{TotalBytes: 100, BytesRestored: 5, BytesSkipped: 75}
	if f := st.Fraction(); f != 0.8 {
		t.Fatalf("Fraction = %v, want 0.8", f)
	}
	if f := (Status{Percent: 0.42, TotalBytes: 100}).Fraction(); f != 0.42 {
		t.Fatalf("percent_done not used: %v", f)
	}
	if f := (Status{}).Fraction(); f != 0 {
		t.Fatalf("empty status: %v", f)
	}
}

func TestTailBuffer(t *testing.T) {
	b := newTail(5)
	b.Write([]byte("abc"))
	b.Write([]byte("defg"))
	if got := string(b.Bytes()); got != "cdefg" {
		t.Fatalf("got %q", got)
	}
	b.Write([]byte("0123456789"))
	if got := string(b.Bytes()); got != "56789" {
		t.Fatalf("got %q", got)
	}
}
