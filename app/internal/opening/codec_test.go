package opening

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParsePublicKeyRoundTripAndValidation(t *testing.T) {
	pub, _, _ := Generate("T-1", holders, 3)
	b, _ := json.Marshal(pub)
	got, err := ParsePublicKey(b)
	if err != nil || got.Pub != pub.Pub || got.Threshold != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	bad := map[string]string{
		"not json":      `{`,
		"unknown field": `{"tenderID":"T","extra":1}`,
		"bad point":     `{"tenderID":"T","threshold":3,"n":5,"pub":"00","holders":["a","b","c","d","e"]}`,
		"bad threshold": strings.Replace(string(b), `"threshold":3`, `"threshold":1`, 1),
		"trailing data": string(b) + `{}`,
	}
	for name, in := range bad {
		if _, err := ParsePublicKey([]byte(in)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestParseShareAndPartial(t *testing.T) {
	_, shares, k, _ := setup(t)
	sb, _ := json.Marshal(shares[0])
	if got, err := ParseShare(sb); err != nil || got != shares[0] {
		t.Fatalf("share: %+v %v", got, err)
	}
	p, _ := PartialDecrypt(shares[0], k)
	pb, _ := json.Marshal(p)
	if got, err := ParsePartial(pb); err != nil || got != p {
		t.Fatalf("partial: %+v %v", got, err)
	}
	if _, err := ParseShare([]byte(`{"scalar":"zz"}`)); err == nil {
		t.Error("share with unknown shape accepted")
	}
	if _, err := ParseShare([]byte(`{"tenderID":"T","holder":"h","index":0,"scalar":"zz"}`)); err == nil {
		t.Error("share with bad scalar accepted")
	}
	if _, err := ParsePartial([]byte(`{"tenderID":"T","holder":"h","index":0,"d":"00"}`)); err == nil {
		t.Error("partial with bad point accepted")
	}
	if _, err := ParsePartial([]byte(`nope`)); err == nil {
		t.Error("garbage accepted")
	}
}
