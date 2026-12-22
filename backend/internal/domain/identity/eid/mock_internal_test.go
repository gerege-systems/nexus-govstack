package eid

import "testing"

// Two registers on the mock are two people: each its own Gerege number, the same every time; the default keeps 400080.
func TestMockGeIDPerRegister(t *testing.T) {
	if mockGeID("AA90010111") != 400080 {
		t.Fatalf("the default person's number changed: %d", mockGeID("AA90010111"))
	}
	a, b := mockGeID("ДЕ00000001"), mockGeID("ТТ90010111")
	if a == b || a == 400080 || a != mockGeID("ДЕ00000001") {
		t.Fatalf("ДЕ00000001 %d, ТТ90010111 %d", a, b)
	}
}
