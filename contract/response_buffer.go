package contract

import (
	"bytes"
	"sync"
)

const maxPooledJSONBufferCapacity = 64 << 10

// Keep the envelopes with the buffer so encoding through an interface
// does not allocate a copy of either envelope on every request.
type jsonBuffer struct {
	bytes.Buffer
	success response
	failure errorResponse
}

var jsonBufferPool = sync.Pool{
	New: func() any {
		buf := new(jsonBuffer)
		buf.Grow(4096)
		return buf
	},
}

func getJSONBuffer() *jsonBuffer {
	return jsonBufferPool.Get().(*jsonBuffer)
}

func putJSONBuffer(buf *jsonBuffer) {
	if buf.prepareForReuse() {
		jsonBufferPool.Put(buf)
	}
}

func (buf *jsonBuffer) prepareForReuse() bool {
	if buf == nil || buf.Cap() > maxPooledJSONBufferCapacity {
		return false
	}
	// Release caller-owned data, including any nested maps and request IDs.
	buf.success = response{}
	buf.failure = errorResponse{}
	buf.Reset()
	return true
}
