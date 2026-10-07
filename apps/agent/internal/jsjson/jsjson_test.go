package jsjson

import "testing"

// The expected string is what node prints for JSON.stringify(JSON.parse(in)).
func TestStringifyMatchesNode(t *testing.T) {
	in := `{"b":1,"a":[1.0,2.50,1e21,-0,"<&>"],"c":{"z":null,"y":"é "},"b":2}`
	want := "{\"b\":2,\"a\":[1,2.5,1e+21,0,\"<&>\"],\"c\":{\"z\":null,\"y\":\"é \"}}"
	if got := Stringify([]byte(in)); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if got := Stringify([]byte("not json")); got != "{}" {
		t.Fatal(got)
	}
}
