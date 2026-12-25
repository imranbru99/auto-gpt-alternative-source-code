package flow

import (
	"strings"
	"testing"
	"unicode/utf16"
)

func TestReadCSV(t *testing.T) {
	for _, x := range []struct{ in, sep, uneven, want, bad string }{
		{"a,b\n1,2\n", "", "stop", "a|b/1|2", ""},
		{"a;b\r\n\"1;5\";\"x \"\"y\"\"\"\r\n", "", "stop", "a|b/1;5|x \"y\"", ""},
		{"a\tb\n1\t\n", "", "stop", "a|b/1|", ""},
		{"a|b\n1|2", "", "stop", "a|b/1|2", ""},
		{"name;note\nx;1,5,6\ny;2,5,6\n", "", "stop", "name|note/x|1,5,6/y|2,5,6", ""},
		{"a,b\n\"two\nlines\",2\n3,4", "", "stop", "a|b/two\nlines|2/3|4", ""},
		{"a,b\n1\n", "", "stop", "", "Line 2"},
		{"a,b\n1\n3,4,5\n5,6", "", "aside", "a|b/5|6", ""},
		{"a,b\n1\n3,4,,\n", "", "fill", "a|b/1|/3|4", ""},
		{"a,b\n3,4,5\n", "", "fill", "", "Line 2"},
		{"a,b\n1,\"never\n2,3\n", "", "stop", "", "line 2 is never closed"},
		{"a,b\n\"x\"y,2\n", "", "stop", "", "after a closing quote"},
		{",A,a\n1,2,3", "", "stop", "Column 1|A|a (2)/1|2|3", ""},
		{"\n\n", "", "stop", "", "empty"},
		{"İd,b\n1,2", "", "stop", "İd|b/1|2", ""},
		{"a,b\r1,2", "comma", "stop", "a|b/1|2", ""},
	} {
		g, _, err := ReadCSV(x.in, CSVOptions{Separator: x.sep, Uneven: x.uneven})
		if x.bad != "" {
			if err == nil || !strings.Contains(err.Error(), x.bad) {
				t.Errorf("%q: %v", x.in, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", x.in, err)
			continue
		}
		got := strings.Join(g.Cols, "|")
		for _, r := range g.Rows {
			got += "/" + strings.Join(r, "|")
		}
		if got != x.want {
			t.Errorf("%q: got %q", x.in, got)
		}
	}
	_, b, _ := ReadCSV("a,b\n1\n\"x\ny\",2\n3,4,5\n", CSVOptions{Uneven: "aside"})
	if len(b) != 2 || b[0].Line != 2 || b[1].Line != 5 || b[1].Raw != "3,4,5" {
		t.Errorf("broken lines: %+v", b)
	}
	if _, _, err := ReadCSV(strings.Repeat("a,", 300)+"\n", CSVOptions{}); err == nil {
		t.Error("too many columns")
	}
	if _, _, err := ReadCSV("a\n"+strings.Repeat("1\n", MaxRows+1), CSVOptions{}); err == nil {
		t.Error("too many rows")
	}
}

func TestDecode(t *testing.T) {
	u16 := func(s string, big bool, bom bool) []byte {
		out := []byte{}
		if bom {
			s = "\ufeff" + s
		}
		for _, u := range utf16.Encode([]rune(s)) {
			if big {
				out = append(out, byte(u>>8), byte(u))
			} else {
				out = append(out, byte(u), byte(u>>8))
			}
		}
		return out
	}
	for _, x := range []struct {
		in        []byte
		want, set string
	}{
		{[]byte("\xef\xbb\xbfSäge"), "Säge", "utf-8"}, {[]byte("S\xe4ge \x80 5"), "Säge € 5", "windows-1252"},
		{u16("Säge, 5", false, true), "Säge, 5", "utf-16le"}, {u16("Säge", true, true), "Säge", "utf-16be"},
		{u16("name,amount", false, false), "name,amount", "utf-16le"}, {u16("name,amount", true, false), "name,amount", "utf-16be"},
	} {
		s, set, err := Decode(x.in, "auto")
		if err != nil || s != x.want || set != x.set {
			t.Errorf("%q: %q %q %v", x.in, s, set, err)
		}
	}
	for _, b := range [][]byte{[]byte("PK\x03\x04zip"), []byte("%PDF-1"), []byte("a\x00b"), []byte("\xff\xfea")} {
		if _, _, err := Decode(b, "auto"); err == nil {
			t.Errorf("%q passed", b)
		}
	}
}

func TestHarmless(t *testing.T) {
	for in, want := range map[string]string{"=1+1": "'=1+1", "-5.20": "-5.20", "+49 30 1": "'+49 30 1", "@x": "'@x", " =cmd": "' =cmd", "＝1": "'＝1", "plain": "plain", "-x": "'-x", "": ""} {
		if got := Harmless(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	b := WriteCSV(&Grid{Cols: []string{"a"}, Rows: [][]string{{""}, {"=HYPERLINK(\"x\")"}, {"a,b"}}}, ',', true)
	if string(b) != "a\r\n\"\"\r\n\"'=HYPERLINK(\"\"x\"\")\"\r\n\"a,b\"\r\n" {
		t.Errorf("%q", b)
	}
}

func TestFormula(t *testing.T) {
	cells := map[string]string{"net": "19.99", "Unit price": "3", "text": "Straße", "from": "2026-01-31", "empty": "", "a": "10", "b": "9", "n": "7"}
	get := func(n string) (string, error) {
		v, ok := cells[n]
		if !ok {
			return "", bad("no %s", n)
		}
		return v, nil
	}
	for in, want := range map[string]string{
		"0.1 + 0.2": "0.3", "net * 3": "59.97", "round(net * 19%, 2)": "3.8", "[Unit price] / 2": "1.5", "1/3": "0.3333333333", "1/3*3": "1", "round(2.5)": "3", "round(-2.5)": "-3", "round(1.005,2)": "1.01",
		"-net - -1": "-18.99", "2 + 3 * 4": "14", "(2+3)*4": "20", "if(a > b, \"more\", \"less\")": "more", "text = \"STRASSE\"": "no", "text=\"straße\"": "yes", "and(a>1, b>1, not(a=b))": "yes", "min(a,b,n)": "7", "max(a,b)": "10",
		"days(from, \"2026-03-01\")": "29", "number(empty, 0) + 1": "1", "length(text)": "6", "part(text, 5, 9)": "ße", "part(text,99,1)": "", "join(text, \" \", a)": "Straße 10", "abs(-3.50)": "3.5", "8 - 3 - 2": "3", "100/10/2": "5",
	} {
		f, err := ParseFormula(in)
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		v, err := f.Eval(get)
		if err != nil || v.Text != want {
			t.Errorf("%s = %q %v, want %q", in, v.Text, err, want)
		}
	}
	for _, in := range []string{"", "1 +", "(1", "foo(1)", "[a", "1 2", "a b", "round()", "round(1,2,3)", "\"x", strings.Repeat("(", 100) + "1", strings.Repeat("-", 100) + "1", "1" + strings.Repeat("+1", 400), "$5", "1.2.3"} {
		if _, err := ParseFormula(in); err == nil {
			t.Errorf("%s was accepted", clip(in, 20))
		}
	}
	for _, in := range []string{"1/0", "text+1", "if(1,2,3)", "missing+1", "empty+1", "round(1, 1.5)", "text > 5"} {
		f, err := ParseFormula(in)
		if err != nil {
			t.Fatal(in, err)
		}
		if v, err := f.Eval(get); err == nil {
			t.Errorf("%s = %v", in, v)
		}
	}
}

func TestNumbers(t *testing.T) {
	for _, s := range []string{"1,234", "1e5", "0x10", "", "--1", "1 000", "١", "1/2", "€5", strings.Repeat("9", 61), "."} {
		if _, err := ParseNumber(s); err == nil {
			t.Errorf("%q passed", s)
		}
	}
	for in, want := range map[string]string{"+5": "5", "-0.00": "0", " 12.50 ": "12.5", ".5": "0.5", "5.": "5"} {
		r, err := ParseNumber(in)
		if err != nil || Decimal(r) != want {
			t.Errorf("%q: %v %v", in, r, err)
		}
	}
	for _, x := range [][3]string{{"1.234,50", "comma", "1234.50"}, {"1,234.50", "point", "1234.50"}, {"(12.00)", "point", "-12.00"}, {"1 234,5", "comma", "1234.5"}, {"5,00-", "comma", "-5.00"}, {"1.23", "comma", "!"}, {"12,34", "point", "!"}, {"", "point", ""}, {"€ 7", "point", "7"}} {
		got, err := tidyNumber(x[0], x[1])
		if err != nil {
			got = "!"
		}
		if got != x[2] {
			t.Errorf("%v: %q", x, got)
		}
	}
}
