package parse

import "testing"

func TestParseOtherConsume(t *testing.T) {
	s := `{"admin_info":{"use_channel":["101"]},"frt":2500,"is_model_mapped":true,"response_model":{"requested_model":"model-x","upstream_model":"model-x-up","returned_model":"model-x-ret"},"stream_status":{"end_reason":"eof","status":"ok"},"upstream_model_name":"model-x-up"}`
	o := ParseOther(s)
	if !o.JSONOK || !o.HasFrt || o.Frt != 2500 {
		t.Fatalf("frt: %+v", o)
	}
	if o.Upstream != "model-x-up" || o.Returned != "model-x-ret" {
		t.Fatalf("models: %+v", o)
	}
	if o.StreamStatus != "ok" || o.EndReason != "eof" {
		t.Fatalf("stream: %+v", o)
	}
}

func TestParseOtherRequestPolicy(t *testing.T) {
	// samples in the new-api rc.51 format: one success, and two error logs of
	// the same request (attempt 1 retried, attempt 2)
	ok := `{"admin_info":{"request_policy":[{"attempt":1,"channel_id":101,"group":"vip","elapsed_ms":1,"decision":{"action":"attempt","reason":"channel_selected","source":"routing"}},{"attempt":1,"channel_id":101,"group":"vip","elapsed_ms":20000,"decision":{"action":"success","reason":"request_completed","source":"upstream"}}],"use_channel":["101"]}}`
	retried := `{"admin_info":{"request_policy":[{"attempt":1,"channel_id":201,"group":"default","elapsed_ms":1,"decision":{"action":"attempt","reason":"channel_selected","source":"routing"}},{"attempt":1,"channel_id":201,"group":"default","status":429,"error_source":"upstream","elapsed_ms":5000,"decision":{"action":"failure","reason":"upstream_failure","source":"upstream"}},{"attempt":1,"channel_id":201,"group":"default","status":429,"error_source":"upstream","elapsed_ms":5000,"decision":{"action":"retry","reason":"retry_status_matched","source":"global"},"health":"unchanged"}],"use_channel":["201"]},"error_code":"","error_type":"openai_error","status_code":429}`
	final := `{"admin_info":{"request_policy":[{"attempt":1,"channel_id":201,"decision":{"action":"attempt"}},{"attempt":1,"channel_id":201,"status":429,"decision":{"action":"failure"}},{"attempt":1,"channel_id":201,"status":429,"decision":{"action":"retry"}},{"attempt":2,"channel_id":301,"decision":{"action":"attempt"}},{"attempt":2,"channel_id":301,"status":500,"error_code":"model_not_found","decision":{"action":"failure","reason":"upstream_failure"}}],"use_channel":["201","301"]},"status_code":500}`

	if o := ParseOther(ok); !o.HasPolicy || o.Attempt != 1 || o.LastAction != "success" || o.Retried() {
		t.Fatalf("ok: %+v", o)
	}
	if o := ParseOther(retried); !o.HasPolicy || o.Attempt != 1 || !o.Retried() || o.StatusCode != 429 {
		t.Fatalf("retried: %+v", o)
	}
	if o := ParseOther(final); o.Attempt != 2 || o.Retried() || o.LastAction != "failure" {
		t.Fatalf("final: %+v", o)
	}
	// older versions: no request_policy, never "retried"
	if o := ParseOther(`{"admin_info":{"use_channel":["1"]},"status_code":503}`); o.HasPolicy || o.Retried() || o.Attempt != 0 {
		t.Fatalf("legacy: %+v", o)
	}
	// odd types do not break the rest
	if o := ParseOther(`{"admin_info":{"request_policy":"x"},"status_code":503}`); o.HasPolicy || o.StatusCode != 503 {
		t.Fatalf("tolerant: %+v", o)
	}
}

func TestParseOtherNonStreamFrt(t *testing.T) {
	o := ParseOther(`{"frt":-1000}`)
	if !o.HasFrt || o.Frt != -1000 {
		t.Fatalf("%+v", o)
	}
}

func TestParseOtherError(t *testing.T) {
	o := ParseOther(`{"error_code":"","error_type":"openai_error","status_code":429}`)
	if !o.HasStatus || o.StatusCode != 429 || o.ErrorCode != "" {
		t.Fatalf("%+v", o)
	}
	o = ParseOther(`{"error_code":123,"status_code":"503"}`)
	if !o.HasStatus || o.StatusCode != 503 || o.ErrorCode != "123" {
		t.Fatalf("tolerant: %+v", o)
	}
}

func TestParseOtherStreamErrors(t *testing.T) {
	o := ParseOther(`{"stream_status":{"status":"error","end_reason":"timeout","errors":["upstream reset"]}}`)
	if o.StreamStatus != "error" || o.EndReason != "timeout" || o.EndError != "upstream reset" {
		t.Fatalf("%+v", o)
	}
}

func TestParseOtherBad(t *testing.T) {
	if o := ParseOther("not json"); o.JSONOK {
		t.Fatal("expected JSONOK=false")
	}
	if o := ParseOther(""); o.JSONOK {
		t.Fatal("expected JSONOK=false")
	}
}

func TestStatusFromContent(t *testing.T) {
	v, ok := StatusFromContent("status_code=429, The request rate limit has been reached.")
	if !ok || v != 429 {
		t.Fatal(v, ok)
	}
	if _, ok := StatusFromContent("no status"); ok {
		t.Fatal("unexpected")
	}
}

func TestNormalizeMsg(t *testing.T) {
	a := NormalizeMsg("status_code=429, The request rate limit has been reached. Please try again later. (request id: 20260101000000000000001AbCdEf01)")
	b := NormalizeMsg("status_code=429, The request rate limit has been reached. Please try again later. (request id: 20260101000000000000002GhIjKl02)")
	if a != b {
		t.Fatalf("not grouped:\n%q\n%q", a, b)
	}
	if a != "The request rate limit has been reached. Please try again later." {
		t.Fatalf("unexpected: %q", a)
	}
	c := NormalizeMsg("upstream 10.1.2.3:8080 failed, trace 3f2a9c1d4e5b6a7f8091 uuid 123e4567-e89b-12d3-a456-426614174000")
	if c != "upstream <ip> failed, trace <hex> uuid <uuid>" {
		t.Fatalf("unexpected: %q", c)
	}
	// model names with digits must survive
	d := NormalizeMsg("No available channel for model gpt-4o-mini under group x")
	if d != "No available channel for model gpt-4o-mini under group x" {
		t.Fatalf("unexpected: %q", d)
	}
}

func TestParseChannelOtherInfo(t *testing.T) {
	ci := ParseChannelOtherInfo(`{"status_reason":"All keys are disabled","status_time":1767225600,"balance_detail":{"x":1}}`)
	if ci.StatusReason != "All keys are disabled" || ci.StatusTime != 1767225600 {
		t.Fatalf("%+v", ci)
	}
}

func TestNormalizeKeepsModelNames(t *testing.T) {
	in := "model gemini-2.5-flash-preview-05-20 not found, key sk-xyzQRS1234567890uvwXYZ1234 invalid"
	got := NormalizeMsg(in)
	want := "model gemini-2.5-flash-preview-05-20 not found, key sk-<id> invalid"
	if got != want {
		t.Fatalf("got %q", got)
	}
}

func TestNormalizeDurations(t *testing.T) {
	if a, b := NormalizeMsg("stream timeout after 12s"), NormalizeMsg("stream timeout after 130s"); a != b || a != "stream timeout after <n>s" {
		t.Fatalf("%q %q", a, b)
	}
}
