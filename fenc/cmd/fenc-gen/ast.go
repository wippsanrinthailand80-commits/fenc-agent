package main

// Type is a FenC type. Ptr is "" (value), "const", or "mut" for pointers.
type Type struct {
	Name string // base type name: primitive, "void", "fenc_str", "fenc_bytes", or a struct name
	Ptr  string // "", "const", "mut"
}

// Field is a named struct member.
type Field struct {
	Name string
	Type Type
}

// Param is a named function parameter.
type Param struct {
	Name string
	Type Type
}

// Method is an interface function. Ret defaults to void.
type Method struct {
	Name   string
	Params []Param
	Ret    Type
}

// Struct is a C-ABI record.
type Struct struct {
	Name   string
	Fields []Field
}

// Interface is a set of functions provided by one runtime.
type Interface struct {
	Name     string
	Provider string // "rust", "zig", ... from @provider("...")
	Methods  []Method
}

// Module is a parsed .fenc file.
type Module struct {
	Name       string
	Structs    []Struct
	Interfaces []Interface
}
