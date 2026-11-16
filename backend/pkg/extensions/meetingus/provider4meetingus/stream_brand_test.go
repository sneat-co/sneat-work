package provider4meetingus

import (
	"errors"
	"strings"
	"testing"
)

func TestStreamBrandValidate(t *testing.T) {
	good := []StreamBrand{DefaultStreamBrand, "Q&A Live", "🎙️ MyShow.tv", StreamBrand(strings.Repeat("é", MaxStreamBrandLen))}
	for _, b := range good {
		if err := b.Validate(); err != nil {
			t.Errorf("%q: %v", b, err)
		}
	}
	bad := []StreamBrand{"", " lead", "trail ", "two\nlines", "tab\there", "sep x", "\xff\xfe",
		StreamBrand(strings.Repeat("é", MaxStreamBrandLen+1))}
	for _, b := range bad {
		if err := b.Validate(); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%q accepted: %v", b, err)
		}
	}
}

// The product passes its brand; the mark is "{brand}  @{channel}" (two
// spaces before "@"), and the longest mark fits the overlay limit.
func TestStreamBrandMark(t *testing.T) {
	got, err := StreamBrand("Q&A Live").Mark("chan_1.x")
	if err != nil || got != "Q&A Live  @chan_1.x" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := StreamBrand("").Mark("chan"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal("bad brand:", err)
	}
	if _, err := DefaultStreamBrand.Mark("bad channel"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal("bad channel:", err)
	}
	long, err := StreamBrand(strings.Repeat("é", MaxStreamBrandLen)).Mark(strings.Repeat("c", 64))
	if err != nil {
		t.Fatal(err)
	}
	if (StreamLayout{OnAir: []string{"s1"}, Overlay: long}).Validate() != nil {
		t.Fatal("the longest mark must fit the overlay limit")
	}
}

// The existing caller keeps its exact text.
func TestStreamMarkDefaultUnchanged(t *testing.T) {
	got, err := StreamMark("chan")
	if err != nil || got != "🎙️ AskStage.tv  @chan" {
		t.Fatalf("%q %v", got, err)
	}
	if prefix := StreamMarkPrefix; prefix != "🎙️ AskStage.tv  @" {
		t.Fatalf("prefix %q", prefix)
	}
}
