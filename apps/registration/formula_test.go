package main

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

var someDay = time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)

func TestFormulas(t *testing.T) {
	sc := scope{today: someDay, values: map[string]any{
		"a": 7.0, "b": "3", "name": "Бат", "empty": "", "yes": true, "born": "2008-03-02", "list": []any{"x", "y"},
		"rows": []any{map[string]any{"n": 1.0, "s": "p"}, map[string]any{"n": 2.5, "s": "q"}, map[string]any{"s": "r"}},
	}}
	for text, want := range map[string]any{
		`1 + 2 * 3`:                         7.0,
		`(1 + 2) * 3`:                       9.0,
		`-a + 10`:                           3.0,
		`0.1 + 0.2`:                         0.3,
		`a % 4`:                             3.0,
		`a + b`:                             10.0,
		`a / 0`:                             nil,
		`a + missing`:                       nil,
		`name + "-" + a`:                    "Бат-7",
		`a > b AND NOT empty`:               true,
		`NOT a = 7`:                         false,
		`!yes || a <> 7`:                    false,
		`missing < 5`:                       false,
		`missing = ""`:                      true,
		`born < "2010-01-01"`:               true,
		`SUM(rows.n)`:                       3.5,
		`COUNT(rows.s)`:                     3.0,
		`rows.1.s`:                          "q",
		`MIN(a, b, 5)`:                      3.0,
		`MAX(rows.n, 2)`:                    2.5,
		`AVG(1, 2, 6)`:                      3.0,
		`MEDIAN(5, 1, 3, 100)`:              4.0,
		`SUM(missing)`:                      nil,
		`ROUND(1.005, 2)`:                   1.01,
		`CEILING(1.2) + FLOOR(1.8)`:         3.0,
		`CONCAT_WS(", ", name, empty, "Б")`: "Бат, Б",
		`LEN(name)`:                         3.0,
		`REPLACE("a-b-c", "-", "")`:         "abc",
		`UPPER_CASE(name)`:                  "БАТ",
		`CONTAINS(list, "x")`:               true,
		`CONTAINS(name, "АТ")`:              true,
		`EMPTY(empty)`:                      true,
		`TODAY()`:                           "2026-03-01",
		`YEAR(TODAY())`:                     2026.0,
		`AGE(born)`:                         17.0,
		`AGE(born, "2026-03-02")`:           18.0,
		`DAYS("2026-02-27", TODAY())`:       2.0,
		`ADD_MONTHS(TODAY(), -1)`:           "2026-02-01",
		`ADD_YEARS(born, 18)`:               "2026-03-02",
		`IF(a > 5, "big", "small")`:         "big",
		`IF(missing, 1)`:                    nil,
		`if(TRUE and true, 'it''s', "no")`:  nil, // see below
		`"a \" b"`:                          `a " b`,
	} {
		if strings.Contains(text, "''") {
			if _, err := parse(text); err == nil {
				t.Errorf("%s is no formula", text)
			}
			continue
		}
		if _, err := parse(text); err != nil {
			t.Errorf("%s: %v", text, err)
		} else if got := formula(text, sc); !reflect.DeepEqual(got, want) {
			t.Errorf("%s is %#v, want %#v", text, got, want)
		}
	}
	for _, text := range []string{`1 +`, `(1`, `NOSUCH(1)`, `a b`, `SUM()`, `"open`, `a..b`, `1 ; 2`, strings.Repeat("(", 5000), strings.Repeat("-", 3000) + "1", strings.Repeat("NOT ", 900) + "a", ""} {
		if _, err := parse(text); err == nil {
			t.Errorf("%.20s was read", text)
		}
	}
	if got := filled("{name} is {AGE(born)}, {missing}.", sc, nil); got != "Бат is 17, ." {
		t.Errorf("got %q", got)
	}
}

func values(pairs ...any) map[string]any {
	out := map[string]any{}
	for i := 0; i < len(pairs); i += 2 {
		out[pairs[i].(string)] = pairs[i+1]
	}
	return out
}

func judged(s *Service, v map[string]any, chosen ...string) *State {
	in := &situation{service: s, lang: "en", today: someDay, values: v, chosen: chosen, catalogs: map[string][]Option{}, claims: map[string]any{}, application: map[string]any{}, documents: map[string]bool{}, paid: map[string]float64{}}
	return in.judge()
}

func faultOf(st *State, field string) string {
	for _, f := range st.Faults {
		if f.Field == field {
			return f.Code
		}
	}
	return ""
}

func TestTheJudgement(t *testing.T) {
	s := example(t, nil)
	st := judged(s, values("activity", "food", "turnover", 1.0, "area", 10.0, "staff", 0.0))
	if len(st.Fees) != 2 || *st.Fees[1].Amount != 25000 || len(st.Documents) != 2 {
		t.Errorf("the fee is by the area, and nobody's health book is needed: %v %v", st.Fees, st.Documents)
	}
	// What was filled in for something that is not asked any more does not count.
	st = judged(s, values("activity", "other", "turnover", 1.0, "area", 10.0))
	if len(st.Fees) != 1 || st.Values["area"] != nil || st.shown["area"] {
		t.Errorf("%v %v", st.Fees, st.Values)
	}
	st = judged(s, values("activity", "none of these", "turnover", "many", "phone", "99112233", "email", "a@", "company_name", "x",
		"owners", []any{values("name", "A", "share", 50.0), values("share", 101.0)}))
	for field, code := range map[string]string{"activity": "CHOICE", "turnover": "NUMBER", "phone": "MASK", "email": "EMAIL", "company_name": "MIN_LENGTH", "owners.1.name": "REQUIRED", "owners.1.share": "MAX", "owners": "RULE"} {
		if got := faultOf(st, field); got != code {
			t.Errorf("%s is %q, want %s", field, got, code)
		}
	}
	// Rules of dates, and a rule of a formula, each with its limit inside.
	s = example(t, func(s *Service) {
		s.Screens[1].Elements = append(s.Screens[1].Elements,
			&Element{ID: "born", Type: "date", Label: Text{"": "Born"}, Rules: &Rules{OlderThan: new(18), YoungerThan: new(65)}},
			&Element{ID: "opens", Type: "date", Label: Text{"": "Opens"}, Rules: &Rules{Earliest: "ADD_DAYS(TODAY(), 1)", Latest: "ADD_MONTHS(TODAY(), 6)"}},
			&Element{ID: "both", Type: "number", Label: Text{"": "Both"}, Formula: "turnover * 2"})
	})
	for _, c := range []struct{ field, value, code string }{
		{"born", "2008-03-01", ""}, {"born", "2008-03-02", "OLDER"}, {"born", "1961-03-01", "YOUNGER"}, {"born", "1961-03-02", ""}, {"born", "2026-02-30", "DATE"},
		{"opens", "2026-03-01", "EARLIEST"}, {"opens", "2026-03-02", ""}, {"opens", "2026-09-02", "LATEST"},
	} {
		if got := faultOf(judged(s, values(c.field, c.value)), c.field); got != c.code {
			t.Errorf("%s of %s is %q, want %q", c.field, c.value, got, c.code)
		}
	}
	if st = judged(s, values("turnover", 4.0, "both", 1.0)); st.Values["both"] != 8.0 {
		t.Errorf("a value that is worked out cannot be given: %v", st.Values["both"])
	}
}

func TestFaultsOfAService(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*Service)
		says   string
	}{
		"a formula of nothing": {func(s *Service) { s.Registrations[0].Fees[0].Formula = "nothing + 1" }, "nothing"},
		"no such role":         {func(s *Service) { s.Roles[0].Approved.To = []string{"nobody"} }, "nobody"},
		"two of an id":         {func(s *Service) { s.Roles[0].ID = "registrar" }, "two"},
		"a circle":             {func(s *Service) { s.Determinants[0].When = &Condition{Not: &Condition{Determinant: "sells_food"}} }, "circle"},
		"a name of formulas":   {func(s *Service) { s.Screens[0].Elements[0].ID = "applicant" }, "meaning"},
		"a result by nobody":   {func(s *Service) { s.Roles[1].Gives = nil }, "no role gives"},
		"a part that is null":  {func(s *Service) { s.Screens[0].Elements[0] = nil }, "null"},
		"a bad pattern":        {func(s *Service) { s.Screens[0].Elements[1].Rules.Pattern = "(" }, "regular"},
		"nobody at first":      {func(s *Service) { s.Start = nil }, "first"},
	} {
		all := example(t, c.change).check()
		found := false
		for _, f := range all {
			found = found || strings.Contains(f.Message, c.says)
		}
		if !found {
			t.Errorf("%s: %v", name, all)
		}
	}
}
