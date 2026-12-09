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

func (h Headers) Set(key, value string) {
	for i := range h.Record.Headers {
		if h.Record.Headers[i].Key == key {
			h.Record.Headers[i].Value = []byte(value)
			return
		}
	}
	h.Record.Headers = append(h.Record.Headers, kgo.RecordHeader{Key: key, Value: []byte(value)})
}

func (h Headers) Keys() []string {
	keys := make([]string, 0, len(h.Record.Headers))
	for _, header := range h.Record.Headers {
		keys = append(keys, header.Key)
	}
	return keys
}
