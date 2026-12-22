package watch

import (
	"testing"
	"time"

	"go.uber.org/goleak"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
)

const testTrip = "trip"

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func TestSubscribersReceivePoint(t *testing.T) {
	live := New()
	first, _, leaveFirst := live.Subscribe(testTrip)
	second, _, leaveSecond := live.Subscribe(testTrip)
	defer leaveFirst()
	defer leaveSecond()

	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	if !live.Publish(domaintrip.Point{ID: 4, TripID: testTrip, Latitude: 1, Longitude: 2, RecordedAt: at}) {
		t.Fatal("точку никто не получил")
	}
	for _, ch := range []<-chan domaintrip.Point{first, second} {
		got := <-ch
		if got.ID != 4 || got.Latitude != 1 || !got.RecordedAt.Equal(at) {
			t.Fatalf("точка = %+v", got)
		}
	}
}

func TestCloseTripStopsSubscriber(t *testing.T) {
	live := New()
	points, stop, leave := live.Subscribe(testTrip)
	defer leave()
	live.Publish(domaintrip.Point{ID: 1, TripID: testTrip})
	live.CloseTrip(testTrip)
	if point := <-points; point.ID != 1 {
		t.Fatalf("точка = %+v", point)
	}
	if _, ok := <-points; ok {
		t.Fatal("буфер не закрыт")
	}
	select {
	case <-stop:
		t.Fatal("завершение поездки оборвало подписку")
	default:
	}
	if live.Publish(domaintrip.Point{TripID: testTrip}) {
		t.Fatal("завершённая подписка приняла точку")
	}
	live.Close()
	<-stop
}

func TestSlowSubscriberIsDropped(t *testing.T) {
	live := New()
	fast, fastStop, leaveFast := live.Subscribe(testTrip)
	_, slowStop, leaveSlow := live.Subscribe(testTrip)
	defer leaveFast()
	defer leaveSlow()

	for i := 0; i < subscriberBuffer; i++ {
		live.Publish(domaintrip.Point{ID: int64(i + 1), TripID: testTrip})
		if got := <-fast; got.ID != int64(i+1) {
			t.Fatalf("быстрый клиент получил %+v", got)
		}
	}
	if !live.Publish(domaintrip.Point{ID: 100, TripID: testTrip}) {
		t.Fatal("быстрый клиент не получил точку")
	}
	select {
	case <-slowStop:
	default:
		t.Fatal("медленный клиент остался в подписке")
	}
	select {
	case got := <-fast:
		if got.ID != 100 {
			t.Fatalf("точка = %+v", got)
		}
	case <-fastStop:
		t.Fatal("быстрый клиент закрыт")
	}
}

func TestCloseStopsSubscriber(t *testing.T) {
	live := New()
	_, stop, leave := live.Subscribe(testTrip)
	defer leave()
	live.Close()
	select {
	case <-stop:
	default:
		t.Fatal("поток не закрыт")
	}
}
