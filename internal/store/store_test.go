package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type getResult struct {
	value string
	found bool
}

func TestInMemoryStore_Get(t *testing.T) {
	tests := []struct {
		name       string
		setBefore  bool
		ttl        time.Duration
		sleepAfter time.Duration
		key        string
		want       getResult
	}{
		{
			name:      "несуществующий ключ",
			setBefore: false,
			key:       "missing",
			want:      getResult{value: "", found: false},
		},
		{
			name:      "существующий ключ без TTL",
			setBefore: true,
			ttl:       0,
			key:       "forever",
			want:      getResult{value: "hello", found: true},
		},
		{
			name:      "TTL ещё не истёк",
			setBefore: true,
			ttl:       100 * time.Millisecond,
			key:       "soon-alive",
			want:      getResult{value: "hello", found: true},
		},
		{
			name:       "TTL уже истёк",
			setBefore:  true,
			ttl:        10 * time.Millisecond,
			sleepAfter: 20 * time.Millisecond,
			key:        "soon-dead",
			want:       getResult{value: "", found: false},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := NewInMemoryStore()

			if tt.setBefore {
				if err := store.Set(tt.key, "hello", tt.ttl); err != nil {
					t.Fatalf("Set(%s) unexpected error: %v", tt.key, err)
				}
			}
			if tt.sleepAfter > 0 {
				time.Sleep(tt.sleepAfter)
			}

			gotValue, gotFound := store.Get(tt.key)
			if gotValue != tt.want.value || gotFound != tt.want.found {
				t.Errorf("Get(%s) = (%q, %v), want (%q, %v)",
					tt.key, gotValue, gotFound, tt.want.value, tt.want.found)
			}
		})
	}
}

func TestInMemoryStore_Set(t *testing.T) {
	tests := []struct {
		name       string
		setBefore  bool
		ttl        time.Duration
		sleepAfter time.Duration
		key, value string
		want       bool
	}{
		{
			name:  "создание нового не существующего ключа",
			ttl:   1 * time.Second,
			key:   "new_key",
			value: "first_new_key",
			want:  true,
		},
		{
			name:       "создание уже существующего ключа",
			setBefore:  true,
			ttl:        1 * time.Second,
			sleepAfter: 2 * time.Second,
			key:        "new_key_2",
			value:      "second_new_key",
			want:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := NewInMemoryStore()

			if tt.setBefore {
				store.Set(tt.key, "old_value", 0)
			}

			store.Set(tt.key, tt.value, tt.ttl)

			if tt.sleepAfter > 0 {
				time.Sleep(tt.sleepAfter)
			}

			_, gotFound := store.Get(tt.key)
			if gotFound != tt.want {
				t.Errorf("Set(%s) and after Get(%s) = (%v), want (%v)",
					tt.key, tt.key, gotFound, tt.want)
			}
		})
	}
}

func TestInMemoryStore_Delete(t *testing.T) {
	tests := []struct {
		name       string
		setBefore  bool
		getAfter   bool
		sleepAfter time.Duration
		ttl        time.Duration
		key        string
		value      string
		want       bool
	}{
		{
			name: "удаление не существующего ключа",
			key:  "not_existing_key",
			want: false,
		},
		{
			name:      "удаление существующего живого ключа",
			setBefore: true,
			getAfter:  true,
			ttl:       10 * time.Millisecond,
			key:       "existing_alive_key",
			value:     "existing_alive_value",
			want:      true,
		},
		{
			name:       "удаление существующего протухшего ключа",
			setBefore:  true,
			ttl:        10 * time.Millisecond,
			sleepAfter: 20 * time.Millisecond,
			key:        "existing_expired_key",
			value:      "existing_expired_value",
			want:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := NewInMemoryStore()
			if tt.setBefore {
				store.Set(tt.key, tt.value, tt.ttl)
			}
			if tt.sleepAfter > 0 {
				time.Sleep(tt.sleepAfter)
			}
			got := store.Delete(tt.key)

			if tt.getAfter {
				_, ok := store.Get(tt.key)
				if ok {
					t.Errorf("Get after Delete returned true but want false")
				}
			}

			if got != tt.want {
				t.Errorf("Delete(%s) = (%v), want (%v)",
					tt.key, got, tt.want)
			}
		})
	}
}

func TestInMemoryStore_ConcurrentAccess(t *testing.T) {
	store := NewInMemoryStore()
	var numGoroutines = 100
	var wg sync.WaitGroup

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 100 {
				key := "key-" + strconv.Itoa(i)
				store.Set(key, key, 0)
				store.Get(key)
				store.Delete(key)
			}
		}()
	}
	wg.Wait()
}

func TestJanitor(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s := NewInMemoryStore()
	go s.RunJanitor(ctx, 10*time.Millisecond)

	s.Set("k", "v", 20*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	_, ok := s.Get("k")
	if ok {
		t.Errorf("The key shouldn't exist, but it does.")
	}
}

// ---------------------------------------------------------------------------
// Лимит памяти
// ---------------------------------------------------------------------------

// hello — размер записи "<однобуквенный ключ>" → "hello": 1 + 5 + 64 = 70 байт.
// Большинство тестов ниже считают лимиты в таких «единицах», чтобы числа было легко проверить в уме.
const hello = 70

// snapshot возвращает used и честно пересчитанную сумму размеров всех записей.
// Оба числа читаются под одной блокировкой, чтобы сравнение было согласованным.
func snapshot(s *InMemoryStore) (used, recounted int64) {
	s.mx.RLock()
	defer s.mx.RUnlock()
	for k, e := range s.m {
		recounted += entrySize(k, e.value)
	}
	return s.used, recounted
}

// assertInvariant проверяет главный инвариант учёта: used == Σ entrySize по всем записям.
func assertInvariant(t *testing.T, s *InMemoryStore) {
	t.Helper()
	if used, recounted := snapshot(s); used != recounted {
		t.Fatalf("invariant broken: used = %d, recount = %d", used, recounted)
	}
}

// assertUsed проверяет инвариант и конкретное значение used.
func assertUsed(t *testing.T, s *InMemoryStore, want int64) {
	t.Helper()
	assertInvariant(t, s)
	if used, _ := snapshot(s); used != want {
		t.Fatalf("used = %d, want %d", used, want)
	}
}

func mustSet(t *testing.T, s *InMemoryStore, key, value string, ttl time.Duration) {
	t.Helper()
	if err := s.Set(key, value, ttl); err != nil {
		t.Fatalf("Set(%q) unexpected error: %v", key, err)
	}
}

func assertSetErr(t *testing.T, s *InMemoryStore, key, value string, want error) {
	t.Helper()
	if err := s.Set(key, value, 0); !errors.Is(err, want) {
		t.Fatalf("Set(%q) error = %v, want %v", key, err, want)
	}
}

func assertValue(t *testing.T, s *InMemoryStore, key, want string) {
	t.Helper()
	if got, ok := s.Get(key); !ok || got != want {
		t.Fatalf("Get(%q) = (%q, %v), want (%q, true)", key, got, ok, want)
	}
}

// assertRemoved проверяет, что ключа физически нет в map (а не просто «не виден» из-за TTL).
func assertRemoved(t *testing.T, s *InMemoryStore, key string) {
	t.Helper()
	if _, ok := s.GetAll(true)[key]; ok {
		t.Fatalf("key %q is still in the map, want removed", key)
	}
}

func TestEntrySize(t *testing.T) {
	tests := []struct {
		name  string
		key   string
		value string
		want  int64
	}{
		{name: "пустая запись — только накладные расходы", want: entryOverhead},
		{name: "a → hello", key: "a", value: "hello", want: hello},
		{name: "длина в байтах, а не в символах", key: "ключ", value: "", want: 8 + entryOverhead},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := entrySize(tt.key, tt.value); got != tt.want {
				t.Errorf("entrySize(%q, %q) = %d, want %d", tt.key, tt.value, got, tt.want)
			}
		})
	}
}

func TestMemoryLimit_Unlimited(t *testing.T) {
	s := NewInMemoryStore() // без опций — без лимита
	big := strings.Repeat("x", 10_000)

	for i := 0; i < 100; i++ {
		mustSet(t, s, "k"+strconv.Itoa(i), big, 0)
	}
	// Даже без лимита used должен вестись корректно.
	assertInvariant(t, s)
}

func TestMemoryLimit_RejectsWhenFull(t *testing.T) {
	s := NewInMemoryStore(WithMaxMemory(3 * hello))
	for _, k := range []string{"a", "b", "c"} {
		mustSet(t, s, k, "hello", 0)
	}
	assertUsed(t, s, 3*hello) // заполнить ровно до лимита разрешено

	assertSetErr(t, s, "d", "hello", ErrMemoryLimit)

	// Отказ не должен ничего испортить.
	for _, k := range []string{"a", "b", "c"} {
		assertValue(t, s, k, "hello")
	}
	assertRemoved(t, s, "d")
	assertUsed(t, s, 3*hello)
}

// Сценарий из docs/memory-limit.md, раздел 6.3.
func TestMemoryLimit_OverwriteUsesDelta(t *testing.T) {
	s := NewInMemoryStore(WithMaxMemory(3 * hello))
	for _, k := range []string{"a", "b", "c"} {
		mustSet(t, s, k, "hello", 0)
	}

	steps := []struct {
		name     string
		key      string
		value    string
		wantErr  error
		wantUsed int64
		wantA    string
	}{
		{name: "новый ключ не влезает", key: "d", value: "hello", wantErr: ErrMemoryLimit, wantUsed: 210, wantA: "hello"},
		{name: "перезапись меньшим освобождает место (delta −3)", key: "a", value: "hi", wantUsed: 207, wantA: "hi"},
		{name: "перезапись бо́льшим сверх лимита (delta +4)", key: "a", value: "hello!", wantErr: ErrMemoryLimit, wantUsed: 207, wantA: "hi"},
		{name: "перезапись бо́льшим в пределах лимита (delta +1)", key: "a", value: "hey", wantUsed: 208, wantA: "hey"},
	}

	// Шаги зависят друг от друга, поэтому идут последовательно, а не как независимые подтесты.
	for _, st := range steps {
		if err := s.Set(st.key, st.value, 0); !errors.Is(err, st.wantErr) {
			t.Fatalf("%s: Set(%q, %q) error = %v, want %v", st.name, st.key, st.value, err, st.wantErr)
		}
		assertUsed(t, s, st.wantUsed)
		assertValue(t, s, "a", st.wantA)
	}
}

func TestMemoryLimit_RepeatedOverwriteDoesNotGrow(t *testing.T) {
	s := NewInMemoryStore(WithMaxMemory(hello)) // места ровно на одну запись

	for i := 0; i < 100; i++ {
		mustSet(t, s, "a", "hello", 0)
	}
	assertUsed(t, s, hello)
}

func TestMemoryLimit_DeleteFreesSpace(t *testing.T) {
	s := NewInMemoryStore(WithMaxMemory(2 * hello))
	mustSet(t, s, "a", "hello", 0)
	mustSet(t, s, "b", "hello", 0)
	assertSetErr(t, s, "c", "hello", ErrMemoryLimit)

	if !s.Delete("a") {
		t.Fatal(`Delete("a") = false, want true`)
	}
	assertUsed(t, s, hello)

	mustSet(t, s, "c", "hello", 0)
	assertUsed(t, s, 2*hello)
}

func TestMemoryLimit_ExpiredKeysFreedOnDemand(t *testing.T) {
	s := NewInMemoryStore(WithMaxMemory(3 * hello))
	mustSet(t, s, "a", "hello", 0) // живой ключ
	mustSet(t, s, "b", "hello", time.Millisecond)
	mustSet(t, s, "c", "hello", time.Millisecond)
	time.Sleep(5 * time.Millisecond)

	// Janitor не запущен: место должен освободить сам Set.
	mustSet(t, s, "d", "hello", 0)

	assertValue(t, s, "a", "hello") // живой ключ не должен пострадать от чистки
	assertValue(t, s, "d", "hello")
	assertRemoved(t, s, "b")
	assertRemoved(t, s, "c")
	assertUsed(t, s, 2*hello)
}

func TestMemoryLimit_ValueTooLarge(t *testing.T) {
	s := NewInMemoryStore(WithMaxMemory(hello))

	// 1 + 6 + 64 = 71 > 70: не влезет даже в пустой стор.
	assertSetErr(t, s, "a", "hello!", ErrValueTooLarge)
	assertUsed(t, s, 0)

	// Ровно 70 — допустимо.
	mustSet(t, s, "a", "hello", 0)
	assertUsed(t, s, hello)

	// И при полном сторе слишком большое значение — это ErrValueTooLarge, а не ErrMemoryLimit:
	// клиенту важно знать, что повторять запрос бессмысленно.
	assertSetErr(t, s, "b", "hello!", ErrValueTooLarge)
	assertUsed(t, s, hello)
}

func TestJanitor_RemovesOnlyExpired(t *testing.T) {
	s := NewInMemoryStore()
	mustSet(t, s, "alive", "hello", 0)
	mustSet(t, s, "alive-ttl", "hello", time.Hour)
	mustSet(t, s, "dead", "hello", time.Millisecond)
	time.Sleep(5 * time.Millisecond)

	s.deleteExpired()

	assertValue(t, s, "alive", "hello")
	assertValue(t, s, "alive-ttl", "hello")
	assertRemoved(t, s, "dead")
	assertUsed(t, s, entrySize("alive", "hello")+entrySize("alive-ttl", "hello"))
}

// Сценарий двойного вычитания из docs/memory-limit.md, раздел 6.4.
// Если не пересчитывать delta после чистки, used окажется 90 вместо 160.
func TestMemoryLimit_DeltaRecomputedAfterCleanup(t *testing.T) {
	s := NewInMemoryStore(WithMaxMemory(3 * hello))
	mustSet(t, s, "a", "hello", time.Millisecond) // старая версия a истечёт
	mustSet(t, s, "b", "hello", 0)
	mustSet(t, s, "x", "hello", time.Millisecond)
	time.Sleep(5 * time.Millisecond)

	newA := strings.Repeat("z", 25) // 1 + 25 + 64 = 90
	mustSet(t, s, "a", newA, 0)

	assertValue(t, s, "a", newA)
	assertValue(t, s, "b", "hello")
	assertRemoved(t, s, "x")
	assertUsed(t, s, 160)
}

func TestMemoryLimit_ConcurrentWritersNeverExceed(t *testing.T) {
	const (
		goroutines = 50
		capacity   = 200
		maxPerG    = 10_000 // страховка от бесконечного цикла, если лимит не работает
	)
	entry := entrySize("g00-0000", "v") // все ключи одинаковой длины → все записи одного размера

	s := NewInMemoryStore(WithMaxMemory(capacity * entry))

	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < maxPerG; i++ {
				err := s.Set(fmt.Sprintf("g%02d-%04d", g, i), "v", 0)
				if errors.Is(err, ErrMemoryLimit) {
					return
				}
				if err != nil {
					t.Errorf("goroutine %d: unexpected error: %v", g, err)
					return
				}
			}
			t.Errorf("goroutine %d: wrote %d keys and never got ErrMemoryLimit", g, maxPerG)
		}(g)
	}
	wg.Wait()

	// Все записи одного размера и без TTL, поэтому стор должен заполниться ровно до лимита:
	// не больше (иначе гонка check-then-act) и не меньше (иначе ложные отказы).
	assertUsed(t, s, capacity*entry)
	if n := len(s.GetAll(true)); n != capacity {
		t.Fatalf("store has %d keys, want %d", n, capacity)
	}
}
