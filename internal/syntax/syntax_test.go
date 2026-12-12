package syntax

import "testing"

func TestHighlightSourceGoAndPython(t *testing.T) {
	spans, ok := HighlightSource("main.go", []byte("package main\n// hi\nfunc main() { x := \"ok\" + 42 }\n"))
	if !ok || len(spans) < 5 {
		t.Fatalf("expected Go highlight spans, ok=%v len=%d", ok, len(spans))
	}
	hasKw, hasComment, hasStr, hasNum := false, false, false, false
	for _, sp := range spans {
		switch sp.Token {
		case TokenKeyword:
			hasKw = true
		case TokenComment:
			hasComment = true
		case TokenString:
			hasStr = true
		case TokenNumber:
			hasNum = true
		}
	}
	if !hasKw || !hasComment || !hasStr || !hasNum {
		t.Fatalf("missing expected token kinds: kw=%v comment=%v str=%v num=%v", hasKw, hasComment, hasStr, hasNum)
	}
}

func TestOutlineGoAndPython(t *testing.T) {
	goSrc := "package a\n\ntype Config struct{}\nfunc (c Config) Name() string {\n\treturn \"ok\"\n}\n"
	doc := Open("a.go", []byte(goSrc))
	if doc == nil {
		t.Fatal("expected Go document")
	}
	syms, trunc := doc.Outline(50)
	if trunc || len(syms) != 2 {
		t.Fatalf("unexpected Go outline: %+v trunc=%v", syms, trunc)
	}
	if syms[0].Kind != "struct" || syms[0].Name != "Config" || syms[0].StartLine != 2 {
		t.Fatalf("unexpected first symbol: %+v", syms[0])
	}
	if syms[1].Kind != "method" || syms[1].Name != "Config.Name()" || syms[1].StartLine != 3 || syms[1].EndLine != 5 {
		t.Fatalf("unexpected second symbol: %+v", syms[1])
	}

	pySrc := "class Greeter:\n    def hello(self):\n        return 1\n\ndef standalone():\n    pass\n"
	pyDoc := Open("app.py", []byte(pySrc))
	pySyms, _ := pyDoc.Outline(50)
	if len(pySyms) != 3 || pySyms[1].Name != "Greeter.hello()" || pySyms[2].Name != "standalone()" {
		t.Fatalf("unexpected Python outline: %+v", pySyms)
	}
}
