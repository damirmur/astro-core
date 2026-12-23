package main

import "testing"

func TestDailyTextProblem(t *testing.T) {
	cases := []struct {
		name string
		s    string
		lang string
		bad  bool
	}{
		{"русский", "Утро спокойное, вечер подходит для встреч. Вывод дня: берегите силы.", "ru", false},
		{"английский", "The morning is calm and the evening is good for meetings. Takeaway: rest.", "en", false},
		{"U+FFFD", "возможны удачны\ufffd \ufffd совпадения", "ru", true},
		{"битый UTF-8", "удачны\xd0 совпадения", "ru", true},
		{"иероглифы", "Утро спокойное 今日适合 встреч.", "ru", true},
		{"английские фразы в русском", "The morning is calm and you can plan meetings. Takeaway: rest and enjoy this day.", "ru", true},
		{"русские фразы в английском", "The morning is calm. Утро спокойное, и вы можете планировать встречи, а вечер подходит для отдыха.", "en", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := dailyTextProblem(c.s, c.lang)
			if (got != "") != c.bad {
				t.Fatalf("dailyTextProblem(%q, %q) = %q, want bad=%v", c.s, c.lang, got, c.bad)
			}
		})
	}
}
