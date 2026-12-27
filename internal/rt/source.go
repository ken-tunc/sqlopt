package rt

import _ "embed"

// Source is the code that is copied next to the generated code. This file is
// not part of it.
//
//go:embed rt.go
var Source []byte

// ArraySource is copied too if the database has arrays.
//
//go:embed array.go
var ArraySource []byte

// JSONSource is copied too if columns with JSON have Go types.
//
//go:embed json.go
var JSONSource []byte

// RangeSource is copied too if the database has ranges.
//
//go:embed range.go
var RangeSource []byte

// TimeSource is copied too if the database has times stored as text.
//
//go:embed time.go
var TimeSource []byte

// ReuseSource is copied too if statements are to be reused.
//
//go:embed reuse.go
var ReuseSource []byte

// RowSecuritySource is copied too if tables rely on row-level security.
//
//go:embed rowsecurity.go
var RowSecuritySource []byte
