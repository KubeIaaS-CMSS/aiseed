package dto

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestBatchLiteralWireRoundTrip(t *testing.T) {
	const request = `{"filter":{"q":"a","source":"local","operation":"openai.chat","source_id":"org/a","presence":"failed"},"strategy":"rolling"}`
	var req BatchRequest
	if err := json.Unmarshal([]byte(request), &req); err != nil {
		t.Fatal(err)
	}
	if req.Filter.SourceID != "org/a" || req.Strategy != "rolling" || req.IDs != nil {
		t.Fatalf("%+v", req)
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var want, got any
	_ = json.Unmarshal([]byte(request), &want)
	_ = json.Unmarshal(data, &got)
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("%s", data)
	}
	const result = `{"items":[{"id":3,"status":"succeeded"},{"id":9,"status":"failed","error":{"code":"NOT_FOUND","message":"not found"}},{"id":7,"status":"not_executed","error":{"code":"BATCH_NOT_EXECUTED","message":"cancelled"}}]}`
	var out BatchResult
	if err := json.Unmarshal([]byte(result), &out); err != nil {
		t.Fatal(err)
	}
	data, err = json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != result {
		t.Fatalf("%s", data)
	}
	preview := BatchPreview{BatchCapabilities: BatchCapabilities{MaxItems: 100, Actions: []string{"delete"}}, Items: []BatchItem{{ID: 3, Name: "model", Status: "eligible"}}}
	data, err = json.Marshal(preview)
	if err != nil || string(data) != `{"max_items":100,"actions":["delete"],"items":[{"id":3,"name":"model","status":"eligible"}]}` {
		t.Fatalf("%s %v", data, err)
	}
}
