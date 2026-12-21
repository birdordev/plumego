package core

import (
	"fmt"
	"testing"
)

func BenchmarkRouteScale(b *testing.B) {
	for _, size := range []int{500, 1000, 5000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			paths := make([]string, size)
			for i := range paths {
				paths[i] = fmt.Sprintf("/v1/tenants/:tenant/projects/:project/resources-%d/:id", i)
			}
			handler := handlerOK()
			b.ReportAllocs()
			for b.Loop() {
				app := New(DefaultConfig(), AppDependencies{})
				for _, path := range paths {
					if err := app.Get(path, handler); err != nil {
						b.Fatal(err)
					}
				}
				if got := len(app.Routes()); got != size {
					b.Fatalf("got %d routes, want %d", got, size)
				}
			}
			b.ReportMetric(float64(size), "routes/op")
		})
	}
}
