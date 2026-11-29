package maintenance

import (
	"encoding/json"
	"testing"

	"gitea.lan/matthew/fog/internal/store"
)

func userMsg(blocks ...string) store.CaseMessage {
	var bs []any
	for _, b := range blocks {
		bs = append(bs, newTextBlock(b))
	}
	body, _ := json.Marshal(userMessage(bs...))
	return store.CaseMessage{Role: "user", Author: "matthew", Content: string(body)}
}

func TestTheOpeningShowsOnlyTheOperatorsWords(t *testing.T) {
	framing := "Kind of case: change\nApp: fin\n\nfin declares no extension seam, so a change has to edit its own code.\n\nThe operator's request follows in their own words.\n"
	got := Transcript([]store.CaseMessage{userMsg(framing, "Offer more fonts")})
	if len(got) != 1 || got[0].Text != "Offer more fonts" {
		t.Fatalf("transcript = %+v", got)
	}
}

func TestAnOldOpeningDropsItsFraming(t *testing.T) {
	old := "Case kind: change\nApp: fin\n\nfin declares no extension seam, so a change has to edit its own code.\n\nThe operator says:\nOffer more fonts\n"
	if got := Transcript([]store.CaseMessage{userMsg(old)}); len(got) != 1 || got[0].Text != "Offer more fonts" {
		t.Fatalf("transcript = %+v", got)
	}
	fromError := "Case kind: fix\nApp: fin\nStarted from flare error group 3.\n"
	if got := Transcript([]store.CaseMessage{userMsg(fromError)}); len(got) != 1 || got[0].Text != "Started from flare error group 3." {
		t.Fatalf("transcript = %+v", got)
	}
}
