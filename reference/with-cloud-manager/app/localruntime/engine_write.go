package localruntime

import (
	"errors"
	"fmt"
	"io"
	"net/http"
)

func executeEngineWrite(client *http.Client, req *http.Request, limit int64, consume func(io.Reader) error) (retErr error) {
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, response.Body.Close()) }()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("container engine returned HTTP %d", response.StatusCode)
	}
	body := &io.LimitedReader{R: response.Body, N: limit + 1}
	if consume == nil {
		_, retErr = io.Copy(io.Discard, body)
	} else {
		retErr = consume(body)
	}
	if body.N == 0 {
		retErr = errors.Join(retErr, errors.New("container engine response exceeds the limit"))
	}
	return retErr
}
