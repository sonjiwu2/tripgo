package config

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Kafka    Kafka
	GRPCAddr string
	HTTP     HTTP
	Log      Log
	DB       DB
	OTEL     OTEL
	Position Position
	Push     Push
}

type HTTP struct {
	Addr              string
	ShutdownTimeout   time.Duration
	ReadTimeout       time.Duration
	ReadHeaderTimeout time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
}

type Log struct {
	Level slog.Level
}

type DB struct {
	URL             string
	MaxConns        int32
	MinConns        int32
	MaxConnLifetime time.Duration
	ConnectTimeout  time.Duration
	QueryTimeout    time.Duration
}

type OTEL struct {
	ServiceName string
	Protocol    string
}

type Position struct {
	CheckInterval time.Duration
	StaleAfter    time.Duration
	Workers       int
	QueueSize     int
	ScanBatchSize int
}

type Push struct {
	Addr    string
	Timeout time.Duration
}

type Kafka struct {
	CommandsTopic string
	DLQTopic      string
	Group         string
	Brokers       []string
	EventsTopic   string
	Timeout       time.Duration
}

type settings struct {
	err error
}

func Load() (Config, error) {
	var src settings
	cfg := Config{
		Kafka: Kafka{
			CommandsTopic: src.text("TRIP_COMMANDS_TOPIC", "trip.commands.v1"),
			DLQTopic:      src.text("TRIP_COMMANDS_DLQ_TOPIC", "trip.commands.v1.dlq"),
			Group:         src.text("CONSUMER_GROUP", "trip-service"),
			Brokers:       src.list("BROKER_BROKERS"),
			EventsTopic:   src.text("TRIP_EVENTS_TOPIC", "trip.events.v1"),
			Timeout:       src.duration("BROKER_REQUEST_TIMEOUT", "3s"),
		},
		GRPCAddr: src.text("GRPC_ADDR"),
		HTTP: HTTP{
			Addr:              src.text("HTTP_ADDR"),
			ShutdownTimeout:   src.duration("SHUTDOWN_TIMEOUT"),
			ReadTimeout:       src.duration("HTTP_READ_TIMEOUT"),
			ReadHeaderTimeout: src.duration("HTTP_READ_HEADER_TIMEOUT"),
			WriteTimeout:      src.duration("HTTP_WRITE_TIMEOUT"),
			IdleTimeout:       src.duration("HTTP_IDLE_TIMEOUT"),
		},
		Log: Log{
			Level: src.logLevel("LOG_LEVEL"),
		},
		DB: DB{
			URL:             src.text("DATABASE_URL"),
			MaxConns:        src.count("DATABASE_MAX_CONNS"),
			MinConns:        src.count("DATABASE_MIN_CONNS"),
			MaxConnLifetime: src.duration("DATABASE_MAX_CONN_LIFETIME"),
			ConnectTimeout:  src.duration("DATABASE_CONNECT_TIMEOUT"),
			QueryTimeout:    src.duration("DATABASE_QUERY_TIMEOUT"),
		},
		OTEL: OTEL{
			ServiceName: src.text("OTEL_SERVICE_NAME"),
			Protocol:    src.text("OTEL_EXPORTER_OTLP_PROTOCOL"),
		},
		Position: Position{
			CheckInterval: src.duration("POSITION_CHECK_INTERVAL", "30s"),
			StaleAfter:    src.duration("POSITION_STALE_AFTER", "60s"),
			Workers:       int(src.count("POSITION_WORKERS", "4")),
			QueueSize:     int(src.count("POSITION_QUEUE_SIZE", "100")),
			ScanBatchSize: int(src.count("POSITION_SCAN_BATCH_SIZE", "100")),
		},
		Push: Push{
			Addr:    src.text("PUSH_GRPC_ADDR"),
			Timeout: src.duration("PUSH_REQUEST_TIMEOUT", "1s"),
		},
	}
	src.text("OTEL_EXPORTER_OTLP_ENDPOINT")
	src.text("OTEL_RESOURCE_ATTRIBUTES")
	sampler := src.text("OTEL_TRACES_SAMPLER")
	if src.err != nil {
		return Config{}, src.err
	}
	src.oneOf("OTEL_EXPORTER_OTLP_PROTOCOL", cfg.OTEL.Protocol, "http/protobuf", "grpc")
	src.oneOf(
		"OTEL_TRACES_SAMPLER",
		sampler,
		"always_on",
		"always_off",
		"traceidratio",
		"parentbased_always_on",
		"parentbased_always_off",
		"parentbased_traceidratio",
	)
	if src.err != nil {
		return Config{}, src.err
	}
	if cfg.DB.MinConns > cfg.DB.MaxConns {
		return Config{}, fmt.Errorf(
			"DATABASE_MIN_CONNS (%d) больше DATABASE_MAX_CONNS (%d)",
			cfg.DB.MinConns,
			cfg.DB.MaxConns,
		)
	}
	return cfg, nil
}

func (s *settings) text(name string, fallback ...string) string {
	if s.err != nil {
		return ""
	}
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" && len(fallback) != 0 {
		return fallback[0]
	}
	if v == "" {
		s.err = fmt.Errorf("не задана переменная %s", name)
		return ""
	}
	return v
}

func (s *settings) duration(name string, fallback ...string) time.Duration {
	raw := s.text(name, fallback...)
	if s.err != nil {
		return 0
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		s.err = fmt.Errorf("%s: не разобрать длительность: %w", name, err)
		return 0
	}
	if d <= 0 {
		s.err = fmt.Errorf("значение %s должно быть больше нуля", name)
		return 0
	}
	return d
}

func (s *settings) count(name string, fallback ...string) int32 {
	raw := s.text(name, fallback...)
	if s.err != nil {
		return 0
	}
	n, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		s.err = fmt.Errorf("%s: нужно целое число: %w", name, err)
		return 0
	}
	if n <= 0 {
		s.err = fmt.Errorf("значение %s должно быть больше нуля", name)
		return 0
	}
	return int32(n)
}

func (s *settings) oneOf(name, value string, allowed ...string) {
	if s.err != nil {
		return
	}
	for _, item := range allowed {
		if value == item {
			return
		}
	}
	s.err = fmt.Errorf("%s=%q, ожидается %s", name, value, strings.Join(allowed, ", "))
}

func (s *settings) logLevel(name string) slog.Level {
	raw := s.text(name)
	if s.err != nil {
		return slog.LevelInfo
	}
	switch strings.ToLower(raw) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		s.err = fmt.Errorf("%s=%q, ожидается debug, info, warn или error", name, raw)
		return slog.LevelInfo
	}
}

func (s *settings) list(name string) []string {
	raw := s.text(name)
	if s.err != nil {
		return nil
	}
	items := strings.Split(raw, ",")
	for i, item := range items {
		items[i] = strings.TrimSpace(item)
		if items[i] == "" {
			s.err = fmt.Errorf("%s содержит пустой адрес", name)
			return nil
		}
	}
	return items
}
