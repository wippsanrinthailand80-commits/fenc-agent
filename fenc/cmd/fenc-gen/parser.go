package main

import "fmt"

// known primitive type names in FenC v0.1
var primitives = map[string]bool{
	"void": true, "bool": true,
	"i8": true, "i16": true, "i32": true, "i64": true,
	"u8": true, "u16": true, "u32": true, "u64": true,
	"isize": true, "usize": true,
	"f32": true, "f64": true,
	"fenc_str": true, "fenc_bytes": true,
}

type parser struct {
	toks []token
	i    int
}

func parse(src string) (*Module, error) {
	toks, err := lex(src)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	return p.parseModule()
}

func (p *parser) peek() token { return p.toks[p.i] }

func (p *parser) next() token {
	t := p.toks[p.i]
	if p.i < len(p.toks)-1 {
		p.i++
	}
	return t
}

func (p *parser) errf(t token, format string, args ...any) error {
	return fmt.Errorf("pos %d: %s", t.pos, fmt.Sprintf(format, args...))
}

func (p *parser) expectPunct(s string) error {
	t := p.peek()
	if t.kind != tokPunct || t.text != s {
		return p.errf(t, "expected %q, got %q", s, t.text)
	}
	p.next()
	return nil
}

func (p *parser) expectIdent() (string, error) {
	t := p.peek()
	if t.kind != tokIdent {
		return "", p.errf(t, "expected identifier, got %q", t.text)
	}
	p.next()
	return t.text, nil
}

func (p *parser) acceptPunct(s string) bool {
	t := p.peek()
	if t.kind == tokPunct && t.text == s {
		p.next()
		return true
	}
	return false
}

func (p *parser) parseModule() (*Module, error) {
	m := &Module{Name: "module"}
	// optional `module name;`
	if p.peek().kind == tokIdent && p.peek().text == "module" {
		p.next()
		name, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		m.Name = name
		if err := p.expectPunct(";"); err != nil {
			return nil, err
		}
	}
	for p.peek().kind != tokEOF {
		if err := p.parseItem(m); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func (p *parser) parseItem(m *Module) error {
	// annotations, e.g. @provider("rust")
	var provider string
	for p.acceptPunct("@") {
		name, err := p.expectIdent()
		if err != nil {
			return err
		}
		if name != "provider" {
			return p.errf(p.peek(), "unknown annotation @%s", name)
		}
		if err := p.expectPunct("("); err != nil {
			return err
		}
		t := p.peek()
		if t.kind != tokString {
			return p.errf(t, "expected string in @provider(...), got %q", t.text)
		}
		provider = t.text
		p.next()
		if err := p.expectPunct(")"); err != nil {
			return err
		}
	}

	kw, err := p.expectIdent()
	if err != nil {
		return err
	}
	switch kw {
	case "struct":
		st, err := p.parseStruct()
		if err != nil {
			return err
		}
		m.Structs = append(m.Structs, *st)
		return nil
	case "interface":
		iface, err := p.parseInterface(provider)
		if err != nil {
			return err
		}
		m.Interfaces = append(m.Interfaces, *iface)
		return nil
	default:
		return p.errf(p.peek(), "expected `struct` or `interface`, got %q", kw)
	}
}

func (p *parser) parseStruct() (*Struct, error) {
	name, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	if err := p.expectPunct("{"); err != nil {
		return nil, err
	}
	st := &Struct{Name: name}
	for !p.acceptPunct("}") {
		if p.peek().kind == tokEOF {
			return nil, p.errf(p.peek(), "unterminated struct %s", name)
		}
		fname, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		if err := p.expectPunct(":"); err != nil {
			return nil, err
		}
		ft, err := p.parseType()
		if err != nil {
			return nil, err
		}
		st.Fields = append(st.Fields, Field{Name: fname, Type: ft})
		// field separator `,` or `;` is optional
		p.acceptPunct(",")
		p.acceptPunct(";")
	}
	return st, nil
}

func (p *parser) parseInterface(provider string) (*Interface, error) {
	name, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	iface := &Interface{Name: name, Provider: provider}
	if err := p.expectPunct("{"); err != nil {
		return nil, err
	}
	for !p.acceptPunct("}") {
		if p.peek().kind == tokEOF {
			return nil, p.errf(p.peek(), "unterminated interface %s", name)
		}
		m, err := p.parseMethod()
		if err != nil {
			return nil, err
		}
		iface.Methods = append(iface.Methods, *m)
	}
	return iface, nil
}

func (p *parser) parseMethod() (*Method, error) {
	kw, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	if kw != "fn" {
		return nil, p.errf(p.peek(), "expected `fn`, got %q", kw)
	}
	name, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	m := &Method{Name: name, Ret: Type{Name: "void"}}
	if err := p.expectPunct("("); err != nil {
		return nil, err
	}
	if !p.acceptPunct(")") {
		for {
			pname, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			if err := p.expectPunct(":"); err != nil {
				return nil, err
			}
			pt, err := p.parseType()
			if err != nil {
				return nil, err
			}
			m.Params = append(m.Params, Param{Name: pname, Type: pt})
			if p.acceptPunct(",") {
				continue
			}
			if err := p.expectPunct(")"); err != nil {
				return nil, err
			}
			break
		}
	}
	// optional `-> type`
	if p.acceptPunct("->") {
		rt, err := p.parseType()
		if err != nil {
			return nil, err
		}
		m.Ret = rt
	}
	// method terminator `;` optional
	p.acceptPunct(";")
	return m, nil
}

func (p *parser) parseType() (Type, error) {
	// pointer: `*const T` | `*mut T`
	if p.acceptPunct("*") {
		var ptr string
		t := p.peek()
		if t.kind == tokIdent && (t.text == "const" || t.text == "mut") {
			ptr = t.text
			p.next()
		} else {
			return Type{}, p.errf(t, "expected `const` or `mut` after `*`, got %q", t.text)
		}
		base, err := p.parseType()
		if err != nil {
			return Type{}, err
		}
		if base.Ptr != "" {
			return Type{}, p.errf(p.peek(), "nested pointers are not supported in FenC v0.1")
		}
		base.Ptr = ptr
		return base, nil
	}
	name, err := p.expectIdent()
	if err != nil {
		return Type{}, err
	}
	return Type{Name: name}, nil
}
