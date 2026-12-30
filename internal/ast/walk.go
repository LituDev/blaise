// Walks through the tree, and through the places in it.

package ast

import "reflect"

// Walk calls visit on every node under n, and on n itself, in source order.
func Walk(n any, visit func(any)) {
	WalkInto(n, func(n any) bool { visit(n); return true })
}

// WalkInto is Walk, but for what is under the nodes that visit says no to.
func WalkInto(n any, visit func(any) bool) { walk(reflect.ValueOf(n), visit) }

func walk(v reflect.Value, visit func(any) bool) {
	switch v.Kind() {
	case reflect.Interface:
		walk(v.Elem(), visit)
	case reflect.Pointer:
		if !v.IsNil() && visit(v.Interface()) {
			walk(v.Elem(), visit)
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				walk(v.Field(i), visit)
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			walk(v.Index(i), visit)
		}
	}
}

// Unparen is e without the parentheses around it.
func Unparen(e Expr) Expr {
	for {
		p, ok := e.(*Paren)
		if !ok {
			return e
		}
		e = p.X
	}
}

// Within is the place that e is a part of, or the same one in parentheses: xs.a for
// xs.a[i], and nil for what is no part of anything.
func Within(e Expr) Expr {
	switch x := e.(type) {
	case *Paren:
		return x.X
	case *Member:
		return x.X
	case *Index:
		return x.X
	case *Slice:
		return x.X
	}
	return nil
}

// Root is what the place e starts with: xs in (xs.a)[i].b.
func Root(e Expr) Expr {
	for in := Within(e); in != nil; in = Within(e) {
		e = in
	}
	return e
}
