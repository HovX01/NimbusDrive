package s3gw

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDecodedBodySize(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*http.Request)
		want  int64
	}{
		{
			name: "content encoding",
			setup: func(r *http.Request) {
				r.ContentLength = 1024
				r.Header.Set("Content-Encoding", "aws-chunked")
				r.Header.Set("X-Amz-Decoded-Content-Length", "900")
			},
			want: 900,
		},
		{
			name: "streaming sha marker",
			setup: func(r *http.Request) {
				r.ContentLength = 1024
				r.Header.Set("X-Amz-Content-Sha256", "STREAMING-AWS4-HMAC-SHA256-PAYLOAD")
				r.Header.Set("X-Amz-Decoded-Content-Length", "900")
			},
			want: 900,
		},
		{
			name: "unknown encoded length uses decoded header",
			setup: func(r *http.Request) {
				r.ContentLength = -1
				r.Header.Set("X-Amz-Content-Sha256", "STREAMING-AWS4-HMAC-SHA256-PAYLOAD")
				r.Header.Set("X-Amz-Decoded-Content-Length", "900")
			},
			want: 900,
		},
		{
			name: "regular request ignores decoded header",
			setup: func(r *http.Request) {
				r.ContentLength = 1024
				r.Header.Set("X-Amz-Decoded-Content-Length", "900")
			},
			want: 1024,
		},
		{
			name: "invalid decoded header falls back",
			setup: func(r *http.Request) {
				r.ContentLength = 1024
				r.Header.Set("Content-Encoding", "aws-chunked")
				r.Header.Set("X-Amz-Decoded-Content-Length", "invalid")
			},
			want: 1024,
		},
		{
			name: "negative decoded header falls back",
			setup: func(r *http.Request) {
				r.ContentLength = 1024
				r.Header.Set("Content-Encoding", "aws-chunked")
				r.Header.Set("X-Amz-Decoded-Content-Length", "-1")
			},
			want: 1024,
		},
		{
			name: "unknown content length stays unknown",
			setup: func(r *http.Request) {
				r.ContentLength = -1
				r.Header.Set("Content-Encoding", "aws-chunked")
			},
			want: -1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPut, "http://example.test/bucket/key", nil)
			tc.setup(r)
			if got := decodedBodySize(r); got != tc.want {
				t.Fatalf("decodedBodySize = %d, want %d", got, tc.want)
			}
		})
	}
}
