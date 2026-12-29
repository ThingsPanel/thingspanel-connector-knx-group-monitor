package main

import (
	"context"
	"testing"
)

func TestControlEncodingAndAuthorization(t *testing.T) {
	for _, tc := range []struct {
		d    string
		v    any
		want float64
	}{{"5.001", float64(100), 100}, {"9.001", float64(30), 30}, {"9.001", float64(5), 5}} {
		b, e := encodeControl(tc.d, tc.v)
		if e != nil {
			t.Fatal(e)
		}
		v, e := decodeDPT(tc.d, b)
		if e != nil || v != tc.want {
			t.Fatalf("%s decoded %v err %v", tc.d, v, e)
		}
	}
	for _, tc := range []struct {
		d string
		v any
	}{{"1.001", 1}, {"5.001", float64(101)}, {"9.001", float64(40)}} {
		if _, e := encodeControl(tc.d, tc.v); e == nil {
			t.Fatal("invalid value accepted")
		}
	}
	h := &handler{bound: map[string]map[string]any{}}
	if _, e := h.control(context.Background(), "unbound", map[string]any{}, []byte(`{"method":"set_switch","params":{"value":true}}`)); e == nil {
		t.Fatal("unbound control allowed")
	}
}
