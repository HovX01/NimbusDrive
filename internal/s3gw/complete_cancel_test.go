package s3gw

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// ctxAwareBlobs honors ctx cancellation like the real Telegram uploader does.
type ctxAwareBlobs struct{ *fakeBlobs }

func (b *ctxAwareBlobs) UploadPart(ctx context.Context, channelID int64, partNo int, name string, r io.Reader, size int64) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return b.fakeBlobs.UploadPart(ctx, channelID, partNo, name, r, size)
}

func TestCompleteMultipartSurvivesClientDisconnect(t *testing.T) {
	svc, srv, ts, _ := newTestServerWithServer(t)
	blobs := &ctxAwareBlobs{newFakeBlobs()}
	svc.Blobs = blobs

	client := awsClient(ts)
	ctx := context.Background()
	bucket, key := ptr("dc-bucket"), ptr("backup.tar")
	if _, err := client.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: bucket}); err != nil {
		t.Fatal(err)
	}
	up, err := client.CreateMultipartUpload(ctx, &awss3.CreateMultipartUploadInput{Bucket: bucket, Key: key})
	if err != nil {
		t.Fatal(err)
	}
	partBodies := [][]byte{testData(5 << 20), []byte("tail-bytes")}
	var completed []types.CompletedPart
	for i, data := range partBodies {
		out, err := client.UploadPart(ctx, &awss3.UploadPartInput{
			Bucket: bucket, Key: key, UploadId: up.UploadId,
			PartNumber: aws.Int32(int32(i + 1)), Body: bytes.NewReader(data),
		})
		if err != nil {
			t.Fatal(err)
		}
		completed = append(completed, types.CompletedPart{PartNumber: aws.Int32(int32(i + 1)), ETag: out.ETag})
	}

	var xml strings.Builder
	xml.WriteString("<CompleteMultipartUpload>")
	for _, p := range completed {
		fmt.Fprintf(&xml, "<Part><PartNumber>%d</PartNumber><ETag>%s</ETag></Part>", *p.PartNumber, *p.ETag)
	}
	xml.WriteString("</CompleteMultipartUpload>")

	// Simulate the S3 client / reverse proxy timing out and disconnecting:
	// the request context is already cancelled before completion runs.
	reqCtx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "/dc-bucket/backup.tar?uploadId="+*up.UploadId, strings.NewReader(xml.String())).WithContext(reqCtx)
	req.Header.Set("Content-Type", "application/xml")
	rec := httptest.NewRecorder()
	srv.completeMultipart(rec, req, *bucket, *key, *up.UploadId)
	if rec.Code != http.StatusOK {
		t.Fatalf("complete after client disconnect = %d: %s", rec.Code, rec.Body.String())
	}

	obj, err := client.GetObject(ctx, &awss3.GetObjectInput{Bucket: bucket, Key: key})
	if err != nil {
		t.Fatalf("get published object: %v", err)
	}
	defer obj.Body.Close()
	got, err := io.ReadAll(obj.Body)
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]byte(nil), partBodies[0]...), partBodies[1]...)
	if !bytes.Equal(got, want) {
		t.Fatalf("object bytes mismatch: got %d bytes want %d", len(got), len(want))
	}
}
