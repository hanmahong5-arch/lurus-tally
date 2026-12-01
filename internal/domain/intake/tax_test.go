package intake

import "testing"

func TestRememberTax(t *testing.T) {
	ok := TaxHold{Found: true, Supplier: true}
	tax, write, err := RememberTax(DirectionIn, " 9131 0000aaa ", ok, false)
	if err != nil || tax != "91310000AAA" || !write {
		t.Fatalf("tax=%q write=%v err=%v", tax, write, err)
	}
	same := ok
	same.Existing = "91310000AAA"
	if _, write, err = RememberTax(DirectionIn, "91310000aaa", same, false); err != nil || write {
		t.Fatalf("already stored write=%v err=%v", write, err)
	}
	spaced := ok
	spaced.Existing = "9131 0000AAA"
	if _, write, err = RememberTax(DirectionIn, "91310000AAA", spaced, false); err != nil || !write {
		t.Fatalf("canonical rewrite write=%v err=%v", write, err)
	}
	other := ok
	other.Existing = "OTHER"
	if _, _, err = RememberTax(DirectionIn, "91310000AAA", other, false); err == nil || err.(*TaxError).Code != "tax_different" {
		t.Fatalf("different: %v", err)
	}
	if _, write, err = RememberTax(DirectionIn, "91310000AAA", other, true); err != nil || !write {
		t.Fatalf("replace write=%v err=%v", write, err)
	}
	taken := ok
	taken.TakenByOther = true
	if _, _, err = RememberTax(DirectionIn, "91310000AAA", taken, true); err == nil || err.(*TaxError).Code != "tax_taken" {
		t.Fatalf("taken: %v", err)
	}
	cases := []struct {
		dir  string
		raw  string
		hold TaxHold
		code string
	}{
		{DirectionOut, "91310000AAA", ok, "tax_not_incoming"},
		{DirectionIn, "", ok, "tax_missing"},
		{DirectionIn, "91310000AAA", TaxHold{}, "tax_partner_missing"},
		{DirectionIn, "91310000AAA", TaxHold{Found: true}, "tax_not_supplier"},
	}
	for _, tc := range cases {
		_, _, err = RememberTax(tc.dir, tc.raw, tc.hold, true)
		got, _ := err.(*TaxError)
		if got == nil || got.Code != tc.code {
			t.Errorf("%s/%q: %v", tc.dir, tc.raw, err)
		}
	}
}
