//go:build integration

package tripcommands

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/sonjiwu2/tripgo/internal/config"
	"github.com/sonjiwu2/tripgo/internal/infra/kafka"
	"github.com/sonjiwu2/tripgo/internal/infra/postgres"
	"github.com/sonjiwu2/tripgo/internal/infra/postgres/transaction"
	"github.com/sonjiwu2/tripgo/internal/infra/telemetry"
	triprepo "github.com/sonjiwu2/tripgo/internal/repository/trip"
	"github.com/sonjiwu2/tripgo/internal/usecase/trip/create"
)

const ioTimeout = 3 * time.Second

type blockedPartition struct {
	ctx     context.Context
	started chan struct{}
	release chan struct{}
}

func (h blockedPartition) Handle(_ context.Context, record *kgo.Record) error {
	if record.Partition != 0 {
		return nil
	}
	close(h.started)
	select {
	case <-h.release:
		return nil
	case <-h.ctx.Done():
		return h.ctx.Err()
	}
}

func TestConsumerPollsWhileAnotherPartitionIsBusy(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	brokers := strings.Split(os.Getenv("BROKER_BROKERS"), ",")
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.RecordPartitioner(kgo.ManualPartitioner()))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	admin := kadm.NewClient(client)
	topic := "trip.partitions.test." + uuid.NewString()
	created, err := admin.CreateTopics(ctx, 2, 1, nil, topic)
	if err != nil || created[topic].Err != nil {
		t.Fatalf("создание топика: %v, %v", err, created[topic].Err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), ioTimeout)
		defer stop()
		_, _ = admin.DeleteGroups(cleanup, topic)
		_, _ = admin.DeleteTopics(cleanup, topic)
	}()
	worker := blockedPartition{ctx: ctx, started: make(chan struct{}), release: make(chan struct{})}
	consumer := kafka.NewConsumer(brokers, topic, topic, ioTimeout, worker, slog.New(slog.NewTextHandler(io.Discard, nil)))
	consumeCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); consumer.Run(consumeCtx) }()
	defer func() {
		close(worker.release)
		stop()
		select {
		case <-done:
		case <-time.After(2 * ioTimeout):
			t.Error("consumer не остановился")
		}
	}()
	if err := client.ProduceSync(ctx, &kgo.Record{Topic: topic, Partition: 0, Value: []byte("slow")}).FirstErr(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-worker.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for offset := int64(1); offset <= 2; offset++ {
		if err := client.ProduceSync(ctx, &kgo.Record{Topic: topic, Partition: 1, Value: []byte("fast")}).FirstErr(); err != nil {
			t.Fatal(err)
		}
		ticker := time.NewTicker(20 * time.Millisecond)
		for {
			offsets, err := admin.FetchOffsets(ctx, topic)
			got, ok := offsets.Lookup(topic, 1)
			if err == nil && ok && got.Err == nil && got.At == offset {
				break
			}
			select {
			case <-ticker.C:
			case <-ctx.Done():
				ticker.Stop()
				t.Fatal("свободная партиция не сохранила оффсет", ctx.Err())
			}
		}
		ticker.Stop()
	}
}

func TestConsumerWithBroker(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	brokerList, dbURL := os.Getenv("BROKER_BROKERS"), os.Getenv("DATABASE_URL")
	if brokerList == "" || dbURL == "" {
		t.Fatal("задайте BROKER_BROKERS и DATABASE_URL для интеграционного теста")
	}
	brokers := strings.Split(brokerList, ",")
	traces := traceRecorder(t)
	pool := openTestDB(t, ctx, dbURL)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	repo := triprepo.New(pool, ioTimeout)
	tx := transaction.NewTxManager(pool, ioTimeout)
	meters, err := telemetry.NewMeters()
	if err != nil {
		t.Fatal(err)
	}
	trips := create.ForCommands(create.New(repo, tx, log, meters.Created), repo)

	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	admin := kadm.NewClient(client)
	topic := "trip.commands.test." + uuid.NewString()
	dlq, group := topic+".dlq", topic
	prepareTopics(t, ctx, admin, group, topic, dlq)

	producer, err := kafka.NewProducer(client, log, topic, ioTimeout)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := NewHandler(trips, producer, log, dlq)
	if err != nil {
		t.Fatal(err)
	}
	startTestConsumer(t, brokers, group, topic, worker, log)

	user, driver, nextDriver := uuid.NewString(), uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), ioTimeout)
		defer cancel()
		if _, err := pool.Exec(ctx, "DELETE FROM trips WHERE user_id = $1", user); err != nil {
			t.Error(err)
		}
	})
	id, nextID, conflictID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	first := testCommand(id, user, driver, 100)
	bad := []byte("{")
	rootCtx, root := otel.Tracer("test").Start(ctx, "send command")
	for i, record := range []*kgo.Record{
		{Topic: topic, Key: []byte(driver), Value: first},
		{Topic: topic, Key: []byte(driver), Value: first},
		{Topic: topic, Key: []byte(driver), Value: bad},
		{Topic: topic, Key: []byte(nextDriver), Value: testCommand(nextID, user, nextDriver, 0)},
		{Topic: topic, Key: []byte(driver), Value: testCommand(conflictID, user, driver, 20)},
	} {
		sendCtx := ctx
		if i == 0 {
			sendCtx = rootCtx
		}
		if err := producer.Send(sendCtx, record); err != nil {
			t.Fatal(err)
		}
	}
	root.End()

	waitCommitted(t, ctx, admin, group, topic, 5)
	checkTripCount(t, ctx, pool, driver, 1)
	checkTripCount(t, ctx, pool, nextDriver, 1)
	checkInbox(t, ctx, pool, id, driver)
	checkInbox(t, ctx, pool, nextID, nextDriver)
	var exists bool
	if err := pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM processed_commands WHERE command_id = $1)", conflictID).Scan(&exists); err != nil || exists {
		t.Fatalf("откат inbox для занятого водителя: exists=%v, err=%v", exists, err)
	}
	checkDLQ(t, ctx, brokers, dlq, topic, driver, bad)
	checkTrace(t, traces.Ended(), root.SpanContext())
}

func openTestDB(t *testing.T, ctx context.Context, url string) *pgxpool.Pool {
	t.Helper()
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpContext(ctx, db, "../../../migrations"); err != nil {
		t.Fatal(err)
	}
	pool, err := postgres.NewPool(ctx, config.DB{
		URL: url, MaxConns: 4, MinConns: 1, MaxConnLifetime: time.Minute,
		ConnectTimeout: ioTimeout, QueryTimeout: ioTimeout,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func prepareTopics(t *testing.T, ctx context.Context, admin *kadm.Client, group, topic, dlq string) {
	t.Helper()
	created, err := admin.CreateTopics(ctx, 1, 1, nil, topic, dlq)
	if err != nil {
		t.Fatal(err)
	}
	for _, response := range created {
		if response.Err != nil {
			t.Fatal(response.Err)
		}
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), ioTimeout)
		defer cancel()
		_, _ = admin.DeleteGroups(ctx, group)
		if _, err := admin.DeleteTopics(ctx, topic, dlq); err != nil {
			t.Error(err)
		}
	})
}

func startTestConsumer(t *testing.T, brokers []string, group, topic string, worker *Handler, log *slog.Logger) {
	t.Helper()
	consumer := kafka.NewConsumer(brokers, group, topic, ioTimeout, worker, log)
	consumeCtx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); consumer.Run(consumeCtx) }()
	t.Cleanup(func() {
		stop()
		select {
		case <-done:
		case <-time.After(2 * ioTimeout):
			t.Error("consumer не остановился")
		}
	})
}

func waitCommitted(t *testing.T, ctx context.Context, admin *kadm.Client, group, topic string, want int64) {
	t.Helper()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		offsets, err := admin.FetchOffsets(ctx, group)
		got, ok := offsets.Lookup(topic, 0)
		if err == nil && ok && got.Err == nil && got.At == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("ожидаю оффсет %d, получил %+v, ошибка %v", want, got, err)
		case <-ticker.C:
		}
	}
}

func checkTripCount(t *testing.T, ctx context.Context, pool *pgxpool.Pool, driver string, want int) {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM trips WHERE driver_id = $1", driver).Scan(&n); err != nil || n != want {
		t.Fatalf("поездки = %d, ожидаю %d, ошибка %v", n, want, err)
	}
}

func checkInbox(t *testing.T, ctx context.Context, pool *pgxpool.Pool, id, driver string) {
	t.Helper()
	var got string
	err := pool.QueryRow(ctx, `SELECT t.driver_id::text FROM processed_commands c JOIN trips t ON t.id = c.trip_id
  WHERE c.command_id = $1`, id).Scan(&got)
	if err != nil || got != driver {
		t.Fatalf("команда %s: driver=%q, err=%v", id, got, err)
	}
}

func checkDLQ(t *testing.T, ctx context.Context, brokers []string, dlq, topic, driver string, bad []byte) {
	t.Helper()
	reader, err := kgo.NewClient(kgo.SeedBrokers(brokers...),
		kgo.ConsumePartitions(map[string]map[int32]kgo.Offset{dlq: {0: kgo.NewOffset().AtStart()}}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	for i, reason := range []string{reasonInvalidJSON, reasonDriverBusy} {
		batch := reader.PollRecords(ctx, 1)
		if err := batch.Err(); err != nil {
			t.Fatal(err)
		}
		r := batch.Records()[0]
		h := kafka.Headers{Record: r}
		if string(r.Key) != driver || h.Get("dlq.reason") != reason || h.Get("dlq.original_topic") != topic {
			t.Fatalf("DLQ = %+v", r)
		}
		if i == 0 && (string(r.Value) != string(bad) || h.Get("dlq.original_offset") != "2") {
			t.Fatalf("DLQ = %+v", r)
		}
	}
}

func traceRecorder(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	previousTracer, previousPropagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	recorder := tracetest.NewSpanRecorder()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	otel.SetTracerProvider(tracer)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(previousTracer)
		otel.SetTextMapPropagator(previousPropagator)
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), ioTimeout)
		defer cancel()
		if err := tracer.Shutdown(ctx); err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
	return recorder
}

func checkTrace(t *testing.T, spans []sdktrace.ReadOnlySpan, root trace.SpanContext) {
	t.Helper()
	var publish, consume trace.SpanContext
	for _, s := range spans {
		if s.SpanContext().TraceID() == root.TraceID() && s.Name() == "publish" && s.Parent().SpanID() == root.SpanID() {
			publish = s.SpanContext()
			break
		}
	}
	for _, s := range spans {
		if s.SpanContext().TraceID() == root.TraceID() && s.Name() == "consume" && publish.IsValid() &&
			s.Parent().SpanID() == publish.SpanID() && s.Parent().IsRemote() {
			consume = s.SpanContext()
			break
		}
	}
	for _, s := range spans {
		if consume.IsValid() && s.SpanContext().TraceID() == root.TraceID() && s.Parent().SpanID() == consume.SpanID() &&
			s.SpanKind() == trace.SpanKindClient && s.Name() == "query INSERT" {
			return
		}
	}
	t.Fatalf("нет цепочки publish -> consume -> PostgreSQL, publish=%s consume=%s", publish.SpanID(), consume.SpanID())
}
