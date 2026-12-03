package main

import "testing"

func TestSpellingEditsAndMarineVariants(t *testing.T) {
	for _, pair := range [][2]string{{"untior", "unitor"}, {"untor", "unitor"}, {"uniitor", "unitor"}, {"unitar", "unitor"}, {"WSS60433", "WSS604330"}} {
		if !oneEdit(pair[0], pair[1]) {
			t.Fatal(pair)
		}
	}
	for _, pair := range [][2]string{{"kit", "kit"}, {"bolt", "boatman"}, {"rope", "hose"}} {
		if oneEdit(pair[0], pair[1]) {
			t.Fatal(pair)
		}
	}
	for _, tc := range []struct {
		input, title string
		want         bool
	}{
		{"untior mini kit", "UNITOR MINI KIT 1/2BARREL", true},
		{"density metter", "unitor density meter", true},
		{"rope 27mm", "rope 28mm", false},
		{"pump A12", "pump A21", false},
		{"oil kit", "oil kit", false},
		{"A UNIT AIR TREATMEN", "A/C UNIT AIR TREATMEN", true},
		{"C UNIT AIR TREATMEN", "A/C UNIT AIR TREATMEN", true},
		{"AIR PUMP 2", "AIR PUMP 1/2", false},
		{"Ac UNIT AIR TREATMEN", "A/C UNIT AIR TREATMEN", true},
		{"AC UNIT AIR TREATMN", "A/C UNIT AIR TREATMEN", true},
		{"A/C UNIT AIR TREATMN", "AC UNIT AIR TREATMEN", true},
		{"unitor minikit", "Unitor Mini Kit 1/2BARREL", true},
		{"mini kit 1/2barre", "Unitor Mini Kit 1/2BARREL", true},
		{"mini kit 12barrel", "Unitor Mini Kit 1/2BARREL", false},
		{"mini kit 1/3barrel", "Unitor Mini Kit 1/2BARREL", false},
	} {
		if _, ok := titleSpelling(words(tc.input), words(tc.title)); ok != tc.want {
			t.Fatal(tc)
		}
	}
}
