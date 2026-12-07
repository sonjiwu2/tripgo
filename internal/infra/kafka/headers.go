package kafka

import "github.com/twmb/franz-go/pkg/kgo"

type Headers struct {
	Record *kgo.Record
}

func (h Headers) Get(key string) string {
	for _, header := range h.Record.Headers {
		if header.Key == key {
			return string(header.Value)
		}
	}
	return ""
}
