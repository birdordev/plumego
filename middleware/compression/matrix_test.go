package compression

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"testing"
)

func BenchmarkCompressionMatrix(b *testing.B) {
	for _, size := range []int{64, 512, 4096, 32768, 262144} {
		for _, kind := range []string{"repeat", "mixed"} {
			data := bytes.Repeat([]byte("a"), size)
			if kind == "mixed" {
				rng := rand.New(rand.NewPCG(1, 2))
				for i := range data {
					data[i] = byte(32 + rng.IntN(95))
				}
			}
			for _, writes := range []int{1, 8} {
				for _, encoding := range []string{"gzip", "identity"} {
					b.Run(fmt.Sprintf("%d/%s/%d/%s", size, kind, writes, encoding), func(b *testing.B) {
						req := httptest.NewRequest("GET", "/", nil)
						req.Header.Set("Accept-Encoding", encoding)
						h := Middleware(DefaultConfig())(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
							w.Header().Set("Content-Type", "text/plain")
							step := size / writes
							for i := 0; i < size; i += step {
								if _, err := w.Write(data[i : i+step]); err != nil {
									panic(err)
								}
							}
						}))
						rec := httptest.NewRecorder()
						h.ServeHTTP(rec, req)
						wire := rec.Body.Len()
						var reader io.Reader = rec.Body
						if encoding == "gzip" {
							gz, err := gzip.NewReader(rec.Body)
							if err != nil {
								b.Fatal(err)
							}
							defer gz.Close()
							reader = gz
						}
						got, err := io.ReadAll(reader)
						if err != nil || !bytes.Equal(got, data) || (rec.Header().Get("Content-Encoding") == "gzip") != (encoding == "gzip") {
							b.Fatal("incorrect representation")
						}
						b.ReportAllocs()
						b.SetBytes(int64(size))
						b.ResetTimer()
						b.RunParallel(func(pb *testing.PB) {
							w := httptest.NewRecorder()
							for pb.Next() {
								*w = httptest.ResponseRecorder{Body: w.Body}
								w.Body.Reset()
								h.ServeHTTP(w, req)
								if w.Code != 200 || w.Body.Len() != wire {
									b.Error("unexpected output")
									return
								}
							}
						})
						b.ReportMetric(float64(wire), "wire-B/op")
					})
				}
			}
		}
	}
}
