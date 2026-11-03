package model

import (
	"strings"
	"testing"
)

func TestExpandDIDs(t *testing.T) {
	cases := map[string]string{
		"+12125550100":                     "+12125550100",
		"+12125550100, +13105550000":       "+12125550100,+13105550000",
		"+12125550198..201":                "+12125550198,+12125550199,+12125550200,+12125550201",
		"+12125550100..+12125550102":       "+12125550100,+12125550101,+12125550102",
		"+12125550100..0":                  "+12125550100",
		"+12125550109..+12125550110,+4420": "+12125550109,+12125550110,+4420",
	}
	for in, want := range cases {
		keys, err := ExpandDIDs(strings.Split(in, ","), 10000)
		if err != nil || strings.Join(keys, ",") != want {
			t.Errorf("%q: %v, %v; want %s", in, keys, err, want)
		}
	}
	for _, in := range []string{"+12125550199..100", "+12125550100..+1212555", "+12125550100..x1", "+12125550100..-1", "+10000000000..+19999999999"} {
		if keys, err := ExpandDIDs(strings.Split(in, ","), 10000); err == nil {
			t.Errorf("%q: %d keys, want an error", in, len(keys))
		}
	}
	if _, err := ExpandDIDs([]string{"+12125550100..199", "+12125550200"}, 100); err == nil {
		t.Error("101 numbers past a max of 100")
	}
	if keys, err := ExpandDIDs([]string{"+12125550100..199"}, 100); err != nil || len(keys) != 100 {
		t.Errorf("100 numbers at a max of 100: %d, %v", len(keys), err)
	}
}
