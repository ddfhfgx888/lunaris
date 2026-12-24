package gateway

import (
	"encoding/json"
	"reflect"
	"testing"
)

// 工具参数恰好叫 default、const、type 等名字时不能被当成关键字删掉。
func TestVertexSchemaKeepsPropertyNames(t *testing.T) {
	var in, want any
	_ = json.Unmarshal([]byte(`{"type":"object","additionalProperties":false,"$schema":"x","required":["default","type"],
		"properties":{"default":{"type":"string","default":"a"},"const":{"type":["integer","null"]},"type":{"type":"string","examples":["b"]},
		"definitions":{"type":"object","properties":{"examples":{"type":"boolean","const":true}}}}}`), &in)
	_ = json.Unmarshal([]byte(`{"type":"object","required":["default","type"],
		"properties":{"default":{"type":"string"},"const":{"type":"integer","nullable":true},"type":{"type":"string"},
		"definitions":{"type":"object","properties":{"examples":{"type":"boolean"}}}}}`), &want)
	if got := sanitizeVertexSchema(in); !reflect.DeepEqual(got, want) {
		b, _ := json.Marshal(got)
		t.Fatalf("%s", b)
	}
}
