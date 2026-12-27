package rt

import (
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
)

// Documents are read strictly: whatever the Go type cannot hold would be lost
// when the value is written back.

var errNull = errors.New("the document is JSON null, which is not the same as NULL in SQL")

// SetJSON binds v as JSON text. Later changes of v have no effect.
func SetJSON[T any](s *State, param int, v T) {
	text, err := json.Marshal(&v, json.Deterministic(true))
	if string(text) == "null" {
		err = errNull // ScanJSON would not accept it
	}
	if err != nil {
		s.fail(fmt.Errorf("%s: value of :%s: %w", s.q.Name, s.q.Params[param], err))
		return
	}
	s.Set(param, string(text)) // SQLite would store []byte as a blob
}

// SetNullJSON is SetJSON, but nil is NULL.
func SetNullJSON[T any](s *State, param int, v *T) {
	if v != nil {
		SetJSON(s, param, *v)
	}
}

// ScanJSON returns a destination for a column with JSON.
func ScanJSON[T any](dst *T) sql.Scanner { return scanJSON[T]{dst: dst} }

// ScanNullJSON is ScanJSON for a column that can be NULL, which becomes nil.
func ScanNullJSON[T any](dst **T) sql.Scanner { return scanJSON[T]{null: dst} }

type scanJSON[T any] struct {
	dst  *T
	null **T // instead of dst
}

func (d scanJSON[T]) Scan(src any) error {
	var text string
	switch src := src.(type) {
	case string:
		text = src
	case []byte:
		text = string(src)
	case nil:
		if d.null != nil {
			*d.null = nil
			return nil
		}
		return errors.New("NULL in a column that is never NULL in the schema")
	default:
		return fmt.Errorf("JSON expected as text, got %T", src)
	}
	if strings.Trim(text, " \t\r\n") == "null" {
		return errNull // Unmarshal would make a zero value of it
	}
	v := new(T)
	if err := json.Unmarshal([]byte(text), v, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	if d.null != nil {
		*d.null = v
	} else {
		*d.dst = *v
	}
	return nil
}
