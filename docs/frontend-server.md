# Серверная часть для фронтенда: пошагово

Что нужно изменить в Go-коде до того, как писать консоль. Зачем консоль и как она устроена, описано в [frontend.md](frontend.md).

Девять шагов. После каждого проект собирается и тесты проходят, поэтому между шагами можно остановиться и сделать коммит.

| Шаг | Что меняется | Зачем это консоли |
|---|---|---|
| [1](#шаг-1-не-отвечать-сохранено-когда-не-сохранено) | Проверка тела запроса и ключа | «Сохранено» значит «сохранено» |
| [2](#шаг-2-ошибки-всегда-в-json) | Ответы 404 и 405 в JSON | Любой ответ разбирается одинаково |
| [3](#шаг-3-часы-которые-можно-подменить) | Подменяемые часы | TTL проверяется без ожидания |
| [4](#шаг-4-stats-и-entries) | `/stats` и `/entries` | Память, сроки и список ключей страницами |
| [5](#шаг-5-кому-сервер-отвечает) | Проверка `Host` и источника запроса | Чужая страница не доберётся до данных |
| [6](#шаг-6-консоль-внутри-бинарника) | Консоль внутри бинарника | `/ui/` работает без Node и CORS |
| [7](#шаг-7-флаги-и-maingo) | Флаги и `main.go` | Всё включается вместе |
| [8](#шаг-8-песочница-в-webassembly) | oredis в WebAssembly | Песочница для сайта и быстрых проверок |
| [9](#шаг-9-flush-сквозь-logging) | `Flush` сквозь `Logging` | Поток событий для монитора |

В блоках с правками строки с `-` удаляются, строки с `+` добавляются, остальные стоят для ориентира. `@@ ... @@` означает пропуск.

Код проверен: шаги применены по порядку к копии репозитория на коммите `422c9aa`, после каждого прошли `go vet` и `go test`. Тесты с `-race` не запускались: на Windows для них нужен компилятор C.

---

## Шаг 1. Не отвечать «сохранено», когда не сохранено

Сейчас `204` приходит и тогда, когда данные потеряны или испорчены:

| Запрос `PUT` | Что происходит | Почему |
|---|---|---|
| `{"value":"x","ttl_seconds":-5}` | `204`, но следующий `GET` даёт `404` | Срок истечения сразу оказывается в прошлом |
| `{"value":"x","ttl_seconds":9223372037}` | То же самое | Секунды умножаются на `time.Second`, `int64` переполняется и становится отрицательным |
| `{"value":"x","ttl":30}` | `204`, ключ живёт вечно | Неизвестное поле молча пропускается |
| `{"valeu":"x"}`, `{}`, `{"value":null}` | `204`, старое значение заменено пустой строкой | Поле типа `string` не отличает «не прислали» от `""` |
| `{"value":"x"}мусор` | `204` | `Decode` читает одно значение JSON и останавливается |
| Ключ `%FF` | `204`, в списке ключ выглядит как `\ufffd` | JSON не хранит байты не в UTF-8, и разные такие ключи сливаются в один |
| Ключ `%2E%2E` | `204`, но из браузера ключ не открыть | По правилам URL `/keys/..` сворачивается в `/` |

В терминале это мелочи. В консоли человек нажимает «Сохранить», видит успех, а ключа нет.

Как чинится:

- **`*string` вместо `string`.** `nil` значит, что поле не прислали. Пустая строка остаётся допустимым значением.
- **Граница TTL проверяется до умножения.** После него уже поздно: число испорчено, и по нему не понять, каким оно было.
- **`DisallowUnknownFields`.** Опечатка в имени поля становится ошибкой. Есть и обратная сторона: старый сервер откажет новому клиенту, если тот пришлёт новое поле. Для хранилища это лучше, чем молча это поле пропустить.
- **`dec.Token()` после `Decode`.** Если тело закончилось, вернётся `io.EOF`. Всё остальное означает лишний текст. Здесь легко ошибиться: чтение хвоста тоже может упереться в `-max-body-size`. Эту ошибку нужно вернуть как есть, иначе клиент получит `400` вместо `413`.

Новый файл `internal/httpapi/validate.go`:

```go
package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"time"
	"unicode/utf8"
)

// Больше этого число секунд не помещается в time.Duration: умножение на time.Second переполнит int64.
const maxTTLSeconds = math.MaxInt64 / int64(time.Second) // 9 223 372 036, примерно 292 года

type setRequest struct {
	Value      *string `json:"value"` // указатель отличает «поля нет» от пустой строки
	TTLSeconds int64   `json:"ttl_seconds"`
}

var errInvalidSet = errors.New("invalid set request")

func decodeSet(body io.Reader) (setRequest, error) {
	var req setRequest
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields() // "ttl" вместо "ttl_seconds" - это ошибка, а не вечный ключ
	if err := dec.Decode(&req); err != nil {
		return req, err
	}
	if _, err := dec.Token(); err == nil {
		return req, errInvalidSet // после JSON идёт что-то ещё
	} else if !errors.Is(err, io.EOF) {
		return req, err // сюда попадёт и MaxBytesError, хендлер ответит 413
	}
	if req.Value == nil || req.TTLSeconds < 0 || req.TTLSeconds > maxTTLSeconds {
		return req, errInvalidSet
	}
	return req, nil
}

// validKey отсекает ключи, которые нельзя показать в JSON или открыть из браузера.
func validKey(k string) bool {
	return utf8.ValidString(k) && k != "." && k != ".."
}
```

Правки в `internal/httpapi/httpapi.go`:

```diff
@@ ... @@

 import (
-	"encoding/json"
 	"errors"
 	"net/http"
@@ ... @@
 }

-type setRequest struct {
-	Value      string `json:"value"`
-	TTLSeconds int    `json:"ttl_seconds"`
-}
-
 type Handler struct {
 	store store.Store
@@ ... @@

 func (h *Handler) Set(w http.ResponseWriter, r *http.Request) {
-	var req setRequest
 	key := r.PathValue("key")

-	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
+	if !validKey(key) {
+		response.Error(w, http.StatusBadRequest, "invalid key")
+		return
+	}
+	req, err := decodeSet(r.Body)
+	if err != nil {
 		var maxErr *http.MaxBytesError
 		if errors.As(err, &maxErr) {
@@ ... @@
 		return
 	}
-	if err := h.store.Set(key, req.Value, time.Duration(req.TTLSeconds)*time.Second); err != nil {
+	if err := h.store.Set(key, *req.Value, time.Duration(req.TTLSeconds)*time.Second); err != nil {
 		switch {
 		case errors.Is(err, store.ErrValueTooLarge):
```

Новый файл `internal/httpapi/validate_test.go`:

```go
package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pickIQ/oredis/internal/middleware"
	"github.com/pickIQ/oredis/internal/store"
)

func TestSet_RejectsBadInput(t *testing.T) {
	for _, tt := range []struct {
		name, path, body string
		want             int
	}{
		{"обычная запись", "/keys/a", `{"value":"x","ttl_seconds":5}`, 204},
		{"пустая строка - это значение", "/keys/a", `{"value":""}`, 204},
		{"пробелы после JSON допустимы", "/keys/a", "{\"value\":\"x\"}\n ", 204},
		{"максимальный TTL", "/keys/a", `{"value":"x","ttl_seconds":9223372036}`, 204},
		{"отрицательный TTL", "/keys/a", `{"value":"x","ttl_seconds":-1}`, 400},
		{"переполнение TTL", "/keys/a", `{"value":"x","ttl_seconds":9223372037}`, 400},
		{"нет value", "/keys/a", `{"valeu":"x"}`, 400},
		{"value: null", "/keys/a", `{"value":null}`, 400},
		{"опечатка в имени TTL", "/keys/a", `{"value":"x","ttl":30}`, 400},
		{"текст после JSON", "/keys/a", `{"value":"x"}garbage`, 400},
		{"ключ не UTF-8", "/keys/%FF", `{"value":"x"}`, 400},
		{"ключ ..", "/keys/%2E%2E", `{"value":"x"}`, 400},
		{"слэш внутри ключа", "/keys/a%2Fb", `{"value":"x"}`, 204},
		{"тело больше лимита", "/keys/a", `{"value":"` + strings.Repeat("x", 200) + `"}`, 413},
		{"лимит превышен хвостом после JSON", "/keys/a", `{"value":"x"}` + strings.Repeat(" ", 200), 413},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := middleware.MaxBodySize(100)(NewRouter(store.NewInMemoryStore()))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("PUT", tt.path, strings.NewReader(tt.body)))
			if w.Code != tt.want {
				t.Errorf("status = %d, want %d, body %s", w.Code, tt.want, w.Body)
			}
		})
	}
}
```

На старом коде падают 9 случаев из 15, после правок проходят все:

```powershell
go test ./internal/httpapi -run TestSet_RejectsBadInput -v
```

## Шаг 2. Ошибки всегда в JSON

README обещает `{"error": "..."}` для любой ошибки. Но на неизвестный адрес и неподходящий метод отвечает не наш код, а сам `ServeMux`, и отвечает простым текстом: `Method Not Allowed`. Клиент, который всегда разбирает JSON, на этом падает.

Первая мысль — зарегистрировать обработчик на `/`, чтобы он ловил всё остальное. Это ломает `405`: запрос `POST /keys/a` подойдёт под `/`, и вместо «метод не поддерживается» вернётся «не найдено», уже без заголовка `Allow`.

Поэтому сначала спрашиваем у `ServeMux`, нашёл ли он маршрут. `mux.Handler(r)` возвращает обработчик и шаблон, ничего не выполняя. Пустой шаблон значит, что маршрута нет, а обработчик — внутренний, с ответом 404 или 405. Его запускаем с подставным `ResponseWriter`: код ответа запоминаем, текст выбрасываем, а заголовки уходят настоящему, поэтому `Allow` сохраняется.

Новый файл `internal/httpapi/errors.go`:

```go
package httpapi

import (
	"net/http"
	"strings"

	"github.com/pickIQ/oredis/internal/response"
)

// statusProbe запоминает код ответа и выбрасывает тело.
type statusProbe struct {
	http.ResponseWriter
	code int
}

func (p *statusProbe) WriteHeader(code int)        { p.code = code }
func (p *statusProbe) Write(b []byte) (int, error) { return len(b), nil }

// jsonErrors переводит в JSON ответы 404 и 405, которые ServeMux пишет сам простым текстом.
func jsonErrors(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, pattern := mux.Handler(r)
		if pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		probe := &statusProbe{ResponseWriter: w}
		h.ServeHTTP(probe, r) // заодно выставит заголовок Allow
		response.Error(w, probe.code, strings.ToLower(http.StatusText(probe.code)))
	})
}
```

Заодно `/healthz` и `/version` получают метод `GET`: сейчас они отвечают `200` и на `POST`.

Правки в `internal/httpapi/httpapi.go`:

```diff
@@ ... @@
 	mux.HandleFunc("PUT /keys/{key}", h.Set)
 	mux.HandleFunc("DELETE /keys/{key}", h.Delete)
-	mux.HandleFunc("/healthz", healthzHandler)
-	mux.HandleFunc("/version", versionHandler)
+	mux.HandleFunc("GET /healthz", healthzHandler)
+	mux.HandleFunc("GET /version", versionHandler)
 	mux.HandleFunc("/panic", panicHandler)

-	return mux
+	return jsonErrors(mux)
 }
```

Новый файл `internal/httpapi/errors_test.go`:

```go
package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pickIQ/oredis/internal/store"
)

func TestRouter_EveryErrorIsJSON(t *testing.T) {
	h := NewRouter(store.NewInMemoryStore())
	for _, tt := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/nope", 404},
		{"PUT", "/keys/", 404},
		{"GET", "/keys/none", 404},
		{"POST", "/keys/a", 405},
		{"POST", "/healthz", 405},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, nil))
		if w.Code != tt.want || w.Header().Get("Content-Type") != "application/json" || !strings.HasPrefix(w.Body.String(), `{"error":`) {
			t.Errorf("%s %s -> %d %q %s", tt.method, tt.path, w.Code, w.Header().Get("Content-Type"), w.Body)
		}
		if tt.want == http.StatusMethodNotAllowed && w.Header().Get("Allow") == "" {
			t.Errorf("%s %s: 405 без заголовка Allow", tt.method, tt.path)
		}
	}
}
```

## Шаг 3. Часы, которые можно подменить

Хранилище само вызывает `time.Now()`, поэтому проверить TTL в 30 секунд можно только за 30 секунд. Песочнице нужно больше: там человек сам двигает время вперёд.

Источник времени становится полем с функцией. По умолчанию это `time.Now`, тесты и песочница передают свою.

В самом Go 1.25 есть ещё `testing/synctest` с поддельным временем внутри тестов, и код для него менять не нужно. Но в браузере он не поможет, поэтому свои часы всё равно нужны.

Правки в `internal/store/store.go`:

```diff
@@ ... @@
 	maxBytes int64
 	used     int64
+	now      func() time.Time
 }

@@ ... @@
 }

+// WithClock подменяет источник времени: нужен тестам и песочнице в браузере.
+func WithClock(now func() time.Time) Option {
+	return func(s *InMemoryStore) { s.now = now }
+}
+
 func NewInMemoryStore(opts ...Option) *InMemoryStore {
-	s := &InMemoryStore{m: make(map[string]entry)}
+	s := &InMemoryStore{m: make(map[string]entry), now: time.Now}
 	for _, opt := range opts {
 		opt(s)
@@ ... @@
 }

-func isExpired(e entry) bool { return !e.expTime.IsZero() && time.Now().After(e.expTime) }
+func (s *InMemoryStore) isExpired(e entry) bool {
+	return !e.expTime.IsZero() && s.now().After(e.expTime)
+}

 func (s *InMemoryStore) Set(key, value string, ttl time.Duration) error {
 	var expTime time.Time
 	if ttl != 0 {
-		expTime = time.Now().Add(ttl)
+		expTime = s.now().Add(ttl)
 	}

@@ ... @@
 		return "", false
 	}
-	if isExpired(e) {
+	if s.isExpired(e) {
 		return "", false
 	}
@@ ... @@
 	result := make(map[string]string, len(s.m))
 	for k, e := range s.m {
-		if !includeExpired && isExpired(e) {
+		if !includeExpired && s.isExpired(e) {
 			continue
 		}
@@ ... @@
 		return false
 	}
-	if isExpired(e) {
+	if s.isExpired(e) {
 		return false
 	}
@@ ... @@
 func (s *InMemoryStore) deleteExpiredLocked() {
 	for k, e := range s.m {
-		if isExpired(e) {
+		if s.isExpired(e) {
 			s.removeLocked(k, e)
 		}
```

`isExpired` стала методом, потому что ей нужны часы хранилища. Компилятор сам покажет все места, где её надо вызвать через `s.`.

## Шаг 4. `/stats` и `/entries`

### Почему не хватает `GET /keys`

Он отдаёт все ключи сразу и вместе со значениями:

| Ключей в хранилище | Размер ответа | Время |
|---|---|---|
| 100 000 | 12,4 МБ | 153 мс |
| 500 000 | 62,4 МБ | 846 мс |

Значение по 100 байт. Консоли нужны три вещи, которых там нет: страница списка, размер записи и оставшийся срок.

### Как устроен ответ

`GET /stats` отвечает за постоянное время: счётчик `used` уже ведётся, а `len(map)` ничего не обходит. Консоль спрашивает его раз в секунду.

`GET /entries?prefix=&after=&limit=&include_expired=` возвращает страницу. Например, с `prefix=session:&limit=1`:

```json
{
  "entries": [
    { "key": "session:1", "value_bytes": 6, "cost": 79, "ttl_ms": 24810, "expired": false }
  ],
  "next": "session:1"
}
```

Решения, которые здесь важны:

- **Массив, а не объект.** `JSON.parse` переставляет ключи, похожие на числа, в начало объекта и оставляет один ключ из одинаковых. В массиве порядок и состав сохраняются.
- **Курсор, а не номер страницы.** Между запросами ключи появляются и исчезают, и «страница 3» съезжает: что-то показывается дважды, что-то пропадает. `after` с последним показанным ключом этого не допускает.
- **Остаток срока, а не момент истечения.** Часы браузера и сервера расходятся. Остаток в миллисекундах от этого не зависит. `null` значит «бессрочно».
- **Значения не отдаются.** Консоль берёт их по одному, когда ключ открыли.

### Как найти 200 ключей из 500 тысяч

`map` в Go не упорядочена, поэтому обойти её придётся целиком. А вот сортировать всё необязательно: достаточно держать под рукой `limit+1` самых маленьких ключей. Для этого подходит куча с самым большим ключом на вершине: новый ключ либо больше вершины и сразу отбрасывается, либо вытесняет её. Лишний, `limit+1`-й ключ отвечает на вопрос «есть ли следующая страница» без второго запроса.

Замер на 500 000 ключей:

| | Время | Память |
|---|---|---|
| `GetAll` | 140 мс | 42 МБ |
| `Entries`, страница 200 | 60 мс | 69 КБ |
| `Stats` | 22 нс | 0 |

Цена: пока идёт обход под `RLock`, запись ждёт, а за ждущей записью встают в очередь и новые чтения, так устроен `sync.RWMutex`. Поэтому список консоль обновляет по действию человека, а раз в секунду опрашивает только `/stats`. Когда 60 мс станут мешать, помогут шарды из планов: каждый обходится под своим замком.

Новый файл `internal/store/inspect.go`:

```go
package store

import (
	"container/heap"
	"slices"
	"strings"
	"time"
)

// Stats считается за O(1): UI опрашивает её раз в секунду, обходить map здесь нельзя.
type Stats struct {
	Keys      int // записей в map, включая истёкшие, но ещё не убранные
	UsedBytes int64
	MaxBytes  int64 // 0 = без лимита
}

func (s *InMemoryStore) Stats() Stats {
	s.mx.RLock()
	defer s.mx.RUnlock()
	return Stats{Keys: len(s.m), UsedBytes: s.used, MaxBytes: s.maxBytes}
}

// EntryInfo - всё о записи, кроме самого значения.
type EntryInfo struct {
	Key        string
	ValueBytes int
	Cost       int64 // entrySize: ключ + значение + entryOverhead
	HasTTL     bool
	TTL        time.Duration // сколько осталось, если HasTTL; у истёкшей записи меньше нуля
	Expired    bool
}

// keyHeap - max-heap: на вершине самый большой ключ, его и выбрасываем первым.
type keyHeap []string

func (h keyHeap) Len() int           { return len(h) }
func (h keyHeap) Less(i, j int) bool { return h[i] > h[j] }
func (h keyHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *keyHeap) Push(x any)        { *h = append(*h, x.(string)) }
func (h *keyHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

// Entries возвращает до limit записей с ключом > after и заданным префиксом, по возрастанию ключа.
// O(n log limit) по времени и O(limit) по памяти: map не упорядочена, поэтому её приходится обойти целиком.
func (s *InMemoryStore) Entries(prefix, after string, limit int, includeExpired bool) (page []EntryInfo, more bool) {
	s.mx.RLock()
	defer s.mx.RUnlock()

	h := make(keyHeap, 0, limit+2)
	for k, e := range s.m {
		if k <= after || !strings.HasPrefix(k, prefix) {
			continue
		}
		if len(h) > limit && k >= h[0] {
			continue // уже есть limit+1 ключей меньше этого
		}
		if !includeExpired && s.isExpired(e) {
			continue
		}
		heap.Push(&h, k)
		if len(h) > limit+1 {
			heap.Pop(&h)
		}
	}
	keys := []string(h)
	slices.Sort(keys)
	if len(keys) > limit {
		keys, more = keys[:limit], true
	}

	now := s.now()
	page = make([]EntryInfo, len(keys))
	for i, k := range keys {
		e := s.m[k]
		info := EntryInfo{Key: k, ValueBytes: len(e.value), Cost: entrySize(k, e.value)}
		if !e.expTime.IsZero() {
			info.HasTTL = true
			info.TTL = e.expTime.Sub(now)
			info.Expired = s.isExpired(e)
		}
		page[i] = info
	}
	return page, more
}

// Sweep - внеочередной проход уборщика (песочница сама решает, когда наступила очередная минута).
func (s *InMemoryStore) Sweep() { s.deleteExpired() }
```

### Отдельный интерфейс

`store.Store` не растёт: консоли нужны другие методы, чем обработчикам ключей, и для них заводится свой маленький интерфейс `Inspector` рядом с тем, кто им пользуется.

Маршруты добавляются через опции, как `WithMaxMemory` в хранилище. Старые вызовы `NewRouter(st)` в тестах продолжают работать. Тем же способом `/panic` становится необязательным: без опции его больше нет.

Новый файл `internal/httpapi/inspect.go`:

```go
package httpapi

import (
	"net/http"
	"strconv"

	"github.com/pickIQ/oredis/internal/response"
	"github.com/pickIQ/oredis/internal/store"
)

// Inspector - то, что нужно консоли. Отдельно от store.Store, чтобы не раздувать основной интерфейс.
type Inspector interface {
	Stats() store.Stats
	Entries(prefix, after string, limit int, includeExpired bool) (page []store.EntryInfo, more bool)
}

type statsResponse struct {
	Keys      int   `json:"keys"`
	UsedBytes int64 `json:"used_bytes"`
	MaxBytes  int64 `json:"max_bytes"`
}

type entryResponse struct {
	Key        string `json:"key"`
	ValueBytes int    `json:"value_bytes"`
	Cost       int64  `json:"cost"`
	TTLMillis  *int64 `json:"ttl_ms"` // null = бессрочно
	Expired    bool   `json:"expired"`
}

type entriesResponse struct {
	Entries []entryResponse `json:"entries"`
	Next    string          `json:"next,omitempty"` // передать в after, чтобы получить следующую страницу
}

const (
	defaultPage = 200
	maxPage     = 1000
)

// WithInspector включает /stats и /entries.
func WithInspector(in Inspector) RouterOption {
	return func(mux *http.ServeMux) {
		mux.HandleFunc("GET /stats", func(w http.ResponseWriter, r *http.Request) {
			st := in.Stats()
			response.JSON(w, http.StatusOK, statsResponse{Keys: st.Keys, UsedBytes: st.UsedBytes, MaxBytes: st.MaxBytes})
		})
		mux.HandleFunc("GET /entries", func(w http.ResponseWriter, r *http.Request) { entries(w, r, in) })
	}
}

func entries(w http.ResponseWriter, r *http.Request, in Inspector) {
	q := r.URL.Query()
	limit := defaultPage
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxPage {
			response.Error(w, http.StatusBadRequest, "invalid limit value")
			return
		}
		limit = n
	}
	includeExpired, err := parseIncludeExpired(r)
	if err != nil {
		response.Error(w, http.StatusBadRequest, "invalid include_expired value")
		return
	}

	page, more := in.Entries(q.Get("prefix"), q.Get("after"), limit, includeExpired)
	out := entriesResponse{Entries: make([]entryResponse, len(page))}
	for i, e := range page {
		out.Entries[i] = entryResponse{Key: e.Key, ValueBytes: e.ValueBytes, Cost: e.Cost, Expired: e.Expired}
		if e.HasTTL {
			ms := e.TTL.Milliseconds()
			out.Entries[i].TTLMillis = &ms
		}
	}
	if more {
		out.Next = page[len(page)-1].Key
	}
	response.JSON(w, http.StatusOK, out)
}
```

Правки в `internal/httpapi/httpapi.go`:

```diff
@@ ... @@

 func (h *Handler) GetAll(w http.ResponseWriter, r *http.Request) {
-	includeExpired := false
-	if v := r.URL.Query().Get("include_expired"); v != "" {
-		b, err := strconv.ParseBool(v)
-		if err != nil {
-			response.Error(w, http.StatusBadRequest, "invalid include_expired value")
-			return
-		}
-		includeExpired = b
+	includeExpired, err := parseIncludeExpired(r)
+	if err != nil {
+		response.Error(w, http.StatusBadRequest, "invalid include_expired value")
+		return
 	}
 	response.JSON(w, http.StatusOK, h.store.GetAll(includeExpired))
 }

+func parseIncludeExpired(r *http.Request) (bool, error) {
+	v := r.URL.Query().Get("include_expired")
+	if v == "" {
+		return false, nil
+	}
+	return strconv.ParseBool(v)
+}
+
 func (h *Handler) Set(w http.ResponseWriter, r *http.Request) {
 	key := r.PathValue("key")
@@ ... @@
 	panic("тестовая паника")
 }
-func NewRouter(s store.Store) http.Handler {
+
+// RouterOption добавляет необязательные маршруты.
+type RouterOption func(*http.ServeMux)
+
+// WithPanicRoute включает /panic: проверка middleware.Recovery при локальной отладке.
+func WithPanicRoute() RouterOption {
+	return func(mux *http.ServeMux) { mux.HandleFunc("/panic", panicHandler) }
+}
+
+func NewRouter(s store.Store, opts ...RouterOption) http.Handler {
 	h := NewHandler(s)
 	mux := http.NewServeMux()
@@ ... @@
 	mux.HandleFunc("GET /healthz", healthzHandler)
 	mux.HandleFunc("GET /version", versionHandler)
-	mux.HandleFunc("/panic", panicHandler)
+	for _, opt := range opts {
+		opt(mux)
+	}

 	return jsonErrors(mux)
```

Новый файл `internal/store/inspect_test.go`:

```go
package store

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// Обход страницами обязан вернуть каждый ключ ровно один раз и по порядку при любом размере страницы.
func TestEntries_PagesCoverEveryKeyOnce(t *testing.T) {
	s := NewInMemoryStore()
	var want []string
	for i := range 1000 {
		k := fmt.Sprintf("user:%04d", i)
		s.Set(k, "v", 0)
		s.Set(fmt.Sprintf("other:%d", i), "v", 0)
		want = append(want, k)
	}
	for _, limit := range []int{1, 7, 100, 999, 1000, 5000} {
		var got []string
		for after, more := "", true; more; {
			var page []EntryInfo
			page, more = s.Entries("user:", after, limit, false)
			if len(page) > limit {
				t.Fatalf("limit=%d: page has %d entries", limit, len(page))
			}
			for _, e := range page {
				got = append(got, e.Key)
				after = e.Key
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("limit=%d: got %d keys, want %d in order", limit, len(got), len(want))
		}
	}
}

func TestEntries_ExpiredAndClock(t *testing.T) {
	now := time.Unix(1_000, 0)
	s := NewInMemoryStore(WithClock(func() time.Time { return now }))
	s.Set("forever", "abc", 0)
	s.Set("short", "x", 30*time.Second)

	now = now.Add(10 * time.Second)
	page, _ := s.Entries("", "", 10, false)
	if len(page) != 2 || page[0].HasTTL || page[1].TTL != 20*time.Second || page[0].Cost != int64(len("forever")+3+entryOverhead) {
		t.Fatalf("unexpected page: %+v", page)
	}

	now = now.Add(21 * time.Second)
	if page, _ = s.Entries("", "", 10, false); len(page) != 1 {
		t.Fatalf("expired key is visible: %+v", page)
	}
	if page, _ = s.Entries("", "", 10, true); len(page) != 2 || !page[1].Expired {
		t.Fatalf("expired key must be listed on request: %+v", page)
	}
	if st := s.Stats(); st.Keys != 2 {
		t.Fatalf("janitor has not run yet, keys = %d", st.Keys)
	}
	s.deleteExpired()
	if st := s.Stats(); st.Keys != 1 || st.UsedBytes != int64(len("forever")+3+entryOverhead) {
		t.Fatalf("after sweep: %+v", st)
	}
}

func bench(b *testing.B, f func(s *InMemoryStore)) {
	s := NewInMemoryStore()
	val := strings.Repeat("x", 100)
	for i := range 500_000 {
		s.Set(fmt.Sprintf("user:%d:session", i), val, 0)
	}
	b.ResetTimer()
	for range b.N {
		f(s)
	}
}

func BenchmarkGetAll500k(b *testing.B) { bench(b, func(s *InMemoryStore) { s.GetAll(false) }) }
func BenchmarkEntries500k(b *testing.B) {
	bench(b, func(s *InMemoryStore) { s.Entries("", "", 200, false) })
}
func BenchmarkStats500k(b *testing.B) { bench(b, func(s *InMemoryStore) { s.Stats() }) }
```

Новый файл `internal/httpapi/inspect_test.go`:

```go
package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pickIQ/oredis/internal/store"
)

func TestInspector(t *testing.T) {
	st := store.NewInMemoryStore(store.WithMaxMemory(1000))
	st.Set("a", "1", 0)
	st.Set("b", "22", time.Minute)
	st.Set("c", "333", 0)
	mux := http.NewServeMux()
	WithInspector(st)(mux)
	get := func(url string, code int, into any) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		if w.Code != code {
			t.Fatalf("%s -> %d, want %d", url, w.Code, code)
		}
		if into != nil {
			if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
				t.Fatal(err)
			}
		}
	}
	var s statsResponse
	get("/stats", 200, &s)
	if s.Keys != 3 || s.MaxBytes != 1000 || s.UsedBytes != 3*64+3+6 {
		t.Fatalf("stats: %+v", s)
	}
	var p entriesResponse
	get("/entries?limit=2", 200, &p)
	if len(p.Entries) != 2 || p.Next != "b" || p.Entries[0].TTLMillis != nil || p.Entries[1].TTLMillis == nil {
		t.Fatalf("page 1: %+v", p)
	}
	p = entriesResponse{}
	get("/entries?limit=2&after=b", 200, &p)
	if len(p.Entries) != 1 || p.Next != "" {
		t.Fatalf("page 2: %+v", p)
	}
	get("/entries?limit=0", 400, nil)
	get("/entries?limit=1001", 400, nil)
	get("/entries?include_expired=maybe", 400, nil)
}
```

Проверить цифры на своей машине:

```powershell
go test ./internal/store -run '^$' -bench 500k -benchmem
```

## Шаг 5. Кому сервер отвечает

Сейчас сервер слушает все сетевые интерфейсы и не спрашивает пароль. Любой в той же сети может читать и менять данные. Адрес по умолчанию поменяется на шаге 7, но `localhost` сам по себе не спасает: рядом с сервером работает браузер, а в нём открыты чужие страницы.

### Приём первый: чужое имя, указывающее на ваш компьютер

Называется DNS rebinding:

1. Человек открывает `http://evil.example:8080`. Страница загружается с сервера злоумышленника.
2. Тот меняет в DNS адрес своего имени на `127.0.0.1`.
3. Страница делает `fetch("/keys")`. Браузер снова узнаёт адрес, приходит в ваш oredis и отдаёт ответ странице: имя и порт не изменились, для браузера это тот же самый сайт.

CORS здесь не участвует вовсе. Но заголовок `Host` подделать страница не может: в нём останется `evil.example:8080`. Значит, сервер должен отвечать только на свои имена: `localhost` и IP-адреса. Похожее правило по той же причине действует в dev-сервере Vite.

Новый файл `internal/middleware/hosts.go`:

```go
package middleware

import (
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/pickIQ/oredis/internal/response"
)

// AllowHosts защищает от DNS rebinding: чужая страница может направить свой домен на 127.0.0.1,
// но подделать заголовок Host на "localhost" или IP-адрес она не может.
func AllowHosts(extra ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host := r.Host
			if h, _, err := net.SplitHostPort(host); err == nil {
				host = h
			}
			host = strings.ToLower(strings.Trim(host, "[]"))
			_, ipErr := netip.ParseAddr(host)
			if ipErr != nil && host != "localhost" && !slices.Contains(extra, host) {
				response.Error(w, http.StatusMisdirectedRequest, "unknown host")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
```

В контейнерах к серверу часто обращаются по имени сервиса, например `http://oredis:8080`. Такие имена перечисляются во флаге `-allowed-hosts`.

### Приём второй: запрос с чужой страницы

Страница `https://evil.example` может прямо написать `fetch("http://localhost:8080/keys/a", {method: "PUT"})`. Сейчас от этого спасает случайность: перед `PUT` браузер посылает пробный запрос `OPTIONS`, сервер отвечает `405`, и до `PUT` дело не доходит. Но `POST` с обычным текстом браузер отправляет без пробного запроса, и первый же маршрут с `POST` окажется открыт для всех.

В Go 1.25 для этого есть `http.CrossOriginProtection`. Она смотрит на заголовки `Sec-Fetch-Site` и `Origin`, которые ставит сам браузер. У curl и Go-клиента их нет, поэтому они проходят.

Новый файл `internal/middleware/origin.go`:

```go
package middleware

import (
	"net/http"

	"github.com/pickIQ/oredis/internal/response"
)

// SameOrigin отклоняет изменяющие запросы, которые браузер отправил с чужого сайта.
// Запросы не из браузера (curl, Go-клиент) проходят: в них нет Sec-Fetch-Site и Origin.
func SameOrigin(next http.Handler) http.Handler {
	p := http.NewCrossOriginProtection()
	p.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response.Error(w, http.StatusForbidden, "cross-origin request rejected")
	}))
	return p.Handler(next)
}
```

Две проверки не заменяют друг друга: `SameOrigin` пропускает DNS rebinding, потому что имя страницы совпадает с `Host`.

Chrome с версии 142 сам спрашивает разрешение, прежде чем пустить страницу к локальному адресу. Это помогает, но рассчитывать на это нельзя: в другом браузере такого вопроса может не быть, а человек может нажать «Разрешить».

> `Access-Control-Allow-Origin: *` здесь ставить нельзя. Любой открытый сайт сможет прочитать всю базу.

При разработке консоли CORS тоже не понадобится. Страница открывается с порта Vite, а запросы к API Vite пересылает серверу сам (`server.proxy`), и для браузера это один адрес. Проверено на прокси, который делает то же самое: `PUT` через него проходит, прямой запрос на другой порт браузер блокирует.

Новый файл `internal/middleware/hosts_test.go`:

```go
package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAllowHosts(t *testing.T) {
	h := AllowHosts("oredis.internal")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for host, want := range map[string]int{
		"localhost:8080": 204, "LOCALHOST": 204, "127.0.0.1:8080": 204, "[::1]:8080": 204, "[::1]": 204, "192.168.1.5:8080": 204,
		"oredis.internal:8080": 204, "evil.com:8080": 421, "localhost.evil.com": 421, "": 421,
	} {
		r := httptest.NewRequest("PUT", "/keys/a", nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("Host %q -> %d, want %d", host, w.Code, want)
		}
	}
}
```

Новый файл `internal/middleware/origin_test.go`:

```go
package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSameOrigin(t *testing.T) {
	h := SameOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for _, tt := range []struct {
		name, method, site, origin string
		want                       int
	}{
		{"curl: нет заголовков браузера", "PUT", "", "", 204},
		{"своя консоль", "PUT", "same-origin", "http://localhost:8080", 204},
		{"чужой сайт", "PUT", "cross-site", "https://evil.example", 403},
		{"чужой сайт, форма без preflight", "POST", "cross-site", "https://evil.example", 403},
		{"другой порт localhost", "PUT", "same-site", "http://localhost:3000", 403},
		{"старый браузер, только Origin", "PUT", "", "https://evil.example", 403},
		{"чтение с чужого сайта: ответ закроет CORS", "GET", "cross-site", "https://evil.example", 204},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(tt.method, "http://localhost:8080/keys/a", nil)
			if tt.site != "" {
				r.Header.Set("Sec-Fetch-Site", tt.site)
			}
			if tt.origin != "" {
				r.Header.Set("Origin", tt.origin)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tt.want {
				t.Errorf("status = %d, want %d", w.Code, tt.want)
			}
		})
	}
}
```

## Шаг 6. Консоль внутри бинарника

`go:embed` кладёт файлы в бинарник при сборке. Три его правила определяют раскладку папок:

- путь не может содержать `..`, поэтому сборка консоли должна попадать внутрь пакета, в `internal/ui/dist`;
- без приставки `all:` пропускаются файлы, имя которых начинается с `_` или `.`, а сборщик может такие создать;
- если папки `dist` нет, проект не компилируется: `pattern all:dist: no matching files found`.

Из последнего следует выбор: собранная консоль хранится в git. Тогда `git clone` и `go run ./cmd/server` работают сразу, без Node. Чтобы история не засорялась, имена файлов делаются постоянными (`console.js`, `console.css`), а CI проверяет, что повторная сборка ничего не меняет.

В `.gitattributes`:

```gitattributes
internal/ui/dist/** -text linguist-generated
```

`-text` здесь не лишний. При `core.autocrlf=true`, обычном для Windows, git заменил бы переводы строк, и файлы на разных машинах отличались бы. `linguist-generated` сворачивает их в просмотре изменений на GitHub.

Готовый `http.FileServerFS` поверх `embed` не подходит. У встроенных файлов нет даты изменения, поэтому он не ставит ни `Last-Modified`, ни `ETag`, и браузер каждый раз качает консоль заново. Свой обработчик считает `ETag` один раз при запуске.

Ещё одна деталь: `/ui/lab` — это не файл, а экран приложения, и на него нужно ответить `index.html`. Но на `/ui/missing.js` нужен честный `404`. Иначе браузер получит HTML вместо скрипта и покажет странную ошибку `Unexpected token '<'`.

Новый файл `internal/ui/ui.go`:

```go
// Package ui отдаёт собранную консоль, вшитую в бинарник.
package ui

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"time"
)

//go:embed all:dist
var embedded embed.FS

type asset struct {
	data []byte
	etag string
}

// Handler отдаёт консоль под префиксом, например "/ui/".
func Handler(prefix string) http.Handler {
	dist, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic(err) // имя папки записано в go:embed, ошибки здесь быть не может
	}
	return newHandler(prefix, dist)
}

func newHandler(prefix string, files fs.FS) http.Handler {
	assets := map[string]asset{}
	err := fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		assets[name] = asset{data: data, etag: `"` + hex.EncodeToString(sum[:8]) + `"`}
		return nil
	})
	if err != nil {
		panic(err) // файлы в памяти: если они не читаются, сломана сама сборка
	}

	return http.StripPrefix(prefix, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Path
		a, ok := assets[name]
		if !ok {
			if path.Ext(name) != "" { // нет такого файла: честный 404, а не index.html вместо скрипта
				http.NotFound(w, r)
				return
			}
			name = "index.html" // маршруты приложения: /ui/keys, /ui/lab
			a = assets[name]
		}
		h := w.Header()
		h.Set("ETag", a.etag)
		h.Set("Cache-Control", "no-cache") // хранить можно, но каждый раз сверять ETag
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(a.data))
	}))
}
```

Пока консоли нет, её место занимает заглушка.

Новый файл `internal/ui/dist/index.html`:

```html
<!doctype html>
<meta charset="utf-8">
<title>oredis</title>
<p>Console is not built yet: see docs/frontend.md</p>
```

Тест работает на файлах в памяти, поэтому не зависит от того, собрана ли консоль.

Новый файл `internal/ui/ui_test.go`:

```go
package ui

import (
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHandler(t *testing.T) {
	h := newHandler("/ui/", fstest.MapFS{
		"index.html": {Data: []byte("<!doctype html><title>console</title>")},
		"console.js": {Data: []byte("console.log(1)")},
	})
	get := func(path, ifNoneMatch string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("If-None-Match", ifNoneMatch)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, tt := range []struct {
		path, contentType string
		want              int
	}{
		{"/ui/", "text/html", 200},
		{"/ui/lab/checks", "text/html", 200}, // маршрут приложения
		{"/ui/console.js", "text/javascript", 200},
		{"/ui/missing.js", "text/plain", 404},
	} {
		w := get(tt.path, "")
		if w.Code != tt.want || !strings.HasPrefix(w.Header().Get("Content-Type"), tt.contentType) {
			t.Errorf("%s -> %d %q, want %d %q", tt.path, w.Code, w.Header().Get("Content-Type"), tt.want, tt.contentType)
		}
	}
	etag := get("/ui/console.js", "").Header().Get("ETag")
	if w := get("/ui/console.js", etag); w.Code != 304 {
		t.Errorf("повторный запрос с ETag %s -> %d, want 304", etag, w.Code)
	}
}
```

## Шаг 7. Флаги и `main.go`

| Флаг | Переменная | По умолчанию | Что делает |
|---|---|---|---|
| `-host` | `OREDIS_HOST` | `localhost` | Адрес, на котором слушать; `0.0.0.0` значит «все интерфейсы» |
| `-allowed-hosts` | `OREDIS_ALLOWED_HOSTS` | пусто | Дополнительные имена через запятую |
| `-ui` | `OREDIS_UI` | `true` | Раздавать консоль на `/ui/` |
| `-debug` | нет | `false` | Включить `/panic` |

**Поведение меняется:** раньше сервер был виден из сети сразу, теперь для этого нужен `-host=0.0.0.0`. Это понадобится и в контейнере.

Два места в `main.go` выглядят лишними, пока не измеришь:

- **Почему `localhost` — это два адреса.** Windows превращает `localhost` в `::1` и `127.0.0.1`, и клиент сначала пробует первый. Если сервер слушает только `127.0.0.1`, curl тратит на каждое новое соединение около 200 мс вместо 2. `net.Listen("tcp", "localhost:8080")` не помогает: Go откроет один адрес, IPv4. Поэтому открываем оба, а `http.Server` умеет обслуживать несколько портов сразу.
- **Почему `ReadHeaderTimeout` равен двум секундам.** Браузеры открывают соединения про запас и ничего в них не пишут. `Shutdown` ждёт такое соединение больше пяти секунд (5,7 с в замере), а на остановку отведено ровно пять, поэтому Ctrl+C заканчивается ошибкой `shutdown failed`. С таймаутом в 2 с остановка занимает 2,1 с и проходит чисто.

Правки в `internal/config/config.go`:

```diff
@@ ... @@
 	"os"
 	"strconv"
+	"strings"
 )

 const (
+	defaultHost        = "localhost"
 	defaultPort        = 8080
 	defaultMaxMemory   = 0       // 0 = без лимита
@@ ... @@

 type Config struct {
-	Port        int
-	MaxMemory   int64
-	MaxBodySize int64
+	Host         string
+	Port         int
+	AllowedHosts []string // имена, кроме localhost и IP-адресов, по которым можно обращаться к серверу
+	UI           bool
+	Debug        bool
+	MaxMemory    int64
+	MaxBodySize  int64
 }

 func Load() (Config, error) {
+	host := envString("OREDIS_HOST", defaultHost)
+	allowedHosts := envString("OREDIS_ALLOWED_HOSTS", "")
+	ui, err := envBool("OREDIS_UI", true)
+	if err != nil {
+		return Config{}, err
+	}
 	port, err := envInt64("OREDIS_PORT", defaultPort)
 	if err != nil {
@@ ... @@

 	var cfg Config
+	flag.StringVar(&cfg.Host, "host", host, "address to listen on; localhost = both loopback addresses, 0.0.0.0 = every interface")
+	flag.StringVar(&allowedHosts, "allowed-hosts", allowedHosts, "extra host names clients may use, comma separated")
+	flag.BoolVar(&cfg.UI, "ui", ui, "serve the web console at /ui/")
+	flag.BoolVar(&cfg.Debug, "debug", false, "enable the /panic route")
 	flag.IntVar(&cfg.Port, "port", int(port), "HTTP server port")
 	flag.Int64Var(&cfg.MaxMemory, "max-memory", maxMemory, "store memory limit in bytes, 0 = unlimited")
 	flag.Int64Var(&cfg.MaxBodySize, "max-body-size", maxBodySize, "max request body size in bytes")
 	flag.Parse()
+	for h := range strings.SplitSeq(allowedHosts, ",") {
+		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
+			cfg.AllowedHosts = append(cfg.AllowedHosts, h)
+		}
+	}
 	if err := cfg.validate(); err != nil {
 		return Config{}, err
@@ ... @@
 }

+func envString(name, def string) string {
+	if v := os.Getenv(name); v != "" {
+		return v
+	}
+	return def
+}
+
+func envBool(name string, def bool) (bool, error) {
+	v := os.Getenv(name)
+	if v == "" {
+		return def, nil
+	}
+	b, err := strconv.ParseBool(v)
+	if err != nil {
+		return false, fmt.Errorf("invalid %s %q: %w", name, v, err)
+	}
+	return b, nil
+}
+
 func envInt64(name string, def int64) (int64, error) {
 	v := os.Getenv(name)
```

Правки в `cmd/server/main.go`:

```diff
@@ ... @@
 import (
 	"context"
-	"fmt"
 	"log"
 	"log/slog"
+	"net"
 	"net/http"
 	"os"
 	"os/signal"
+	"strconv"
 	"syscall"
 	"time"
@@ ... @@
 	"github.com/pickIQ/oredis/internal/middleware"
 	"github.com/pickIQ/oredis/internal/store"
+	"github.com/pickIQ/oredis/internal/ui"
 )

@@ ... @@
 	go st.RunJanitor(ctx, time.Minute)

+	opts := []httpapi.RouterOption{httpapi.WithInspector(st)}
+	if cfg.Debug {
+		opts = append(opts, httpapi.WithPanicRoute())
+	}
+	mux := http.NewServeMux()
+	mux.Handle("/", httpapi.NewRouter(st, opts...))
+	if cfg.UI {
+		mux.Handle("GET /ui/", ui.Handler("/ui/"))
+		mux.Handle("GET /{$}", http.RedirectHandler("/ui/", http.StatusFound))
+	}
+
 	srv := &http.Server{
-		Addr: fmt.Sprintf(":%d", cfg.Port),
+		ReadHeaderTimeout: 2 * time.Second, // меньше таймаута остановки: браузер держит соединения про запас
 		Handler: middleware.Logging(middleware.Recovery(
-			middleware.MaxBodySize(cfg.MaxBodySize)(httpapi.NewRouter(st)),
+			middleware.AllowHosts(cfg.AllowedHosts...)(
+				middleware.SameOrigin(
+					middleware.MaxBodySize(cfg.MaxBodySize)(mux),
+				),
+			),
 		)),
 	}

-	go func() {
-		slog.Info("server starting on", "port", srv.Addr)
-		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
-			log.Fatal(err)
-		}
-	}()
+	listeners, err := listen(cfg.Host, cfg.Port)
+	if err != nil {
+		log.Fatal(err)
+	}
+	for _, ln := range listeners {
+		go func() {
+			slog.Info("listening", "addr", ln.Addr().String())
+			if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
+				log.Fatal(err)
+			}
+		}()
+	}

 	<-ctx.Done()
@@ ... @@
 	}
 }
+
+// listen открывает порт. Для localhost нужны оба loopback-адреса: если слушать только 127.0.0.1,
+// клиент сначала пробует ::1, и на Windows каждое новое соединение теряет около 200 мс.
+func listen(host string, port int) ([]net.Listener, error) {
+	hosts := []string{host}
+	if host == "localhost" {
+		hosts = []string{"127.0.0.1", "::1"}
+	}
+	var listeners []net.Listener
+	for _, h := range hosts {
+		ln, err := net.Listen("tcp", net.JoinHostPort(h, strconv.Itoa(port)))
+		if err != nil && len(listeners) == 0 {
+			return nil, err
+		}
+		if err != nil { // IPv6 может быть выключен: IPv4 уже открыт, работаем с ним
+			slog.Warn("cannot listen", "host", h, "err", err)
+			continue
+		}
+		listeners = append(listeners, ln)
+	}
+	return listeners, nil
+}
```

Порядок обёрток важен. `Logging` снаружи, чтобы в журнал попадали и отказы. `AllowHosts` раньше всего остального: чужому имени незачем доходить даже до разбора запроса.

### Проверка

Запустить сервер:

```powershell
go run ./cmd/server -max-memory=4096 -debug
```

В другом окне PowerShell 7:

```powershell
curl.exe -i -X PUT -d '{"value":"x","ttl_seconds":60}' http://localhost:8080/keys/a
```

```powershell
curl.exe -i http://localhost:8080/entries
```

Остальное по таблице:

| Запрос | Ответ |
|---|---|
| `GET /` | `302` на `/ui/` |
| `GET /ui/lab` | `200`, страница консоли |
| `PUT /keys/a` с `{"value":"x","ttl_seconds":-5}` | `400` `{"error":"invalid input data"}` |
| `PUT /keys/%FF` | `400` `{"error":"invalid key"}` |
| `POST /stats` | `405` `{"error":"method not allowed"}` |
| `GET /keys` с заголовком `Host: evil.example` | `421` `{"error":"unknown host"}` |
| `PUT /keys/a` с заголовком `Sec-Fetch-Site: cross-site` | `403` `{"error":"cross-origin request rejected"}` |
| `GET /panic` с `-debug` и без него | `500` и `404` |

## Шаг 8. Песочница в WebAssembly

Go умеет собираться в WebAssembly, и это почти готовая песочница: тот же роутер, та же проверка запросов, тот же учёт памяти, только без сети. Программа внутри вкладки сама собирает `http.Request`, передаёт его роутеру и возвращает ответ в JavaScript.

Новый файл `cmd/wasm/main.go`:

```go
//go:build js && wasm

// Песочница: настоящий роутер oredis во вкладке браузера, с управляемым временем.
package main

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"syscall/js"
	"time"

	"github.com/pickIQ/oredis/internal/httpapi"
	"github.com/pickIQ/oredis/internal/middleware"
	"github.com/pickIQ/oredis/internal/store"
)

const janitorInterval = time.Minute // как в cmd/server

type recorder struct {
	code int
	hdr  http.Header
	body bytes.Buffer
}

func (r *recorder) Header() http.Header         { return r.hdr }
func (r *recorder) Write(b []byte) (int, error) { return r.body.Write(b) }
func (r *recorder) WriteHeader(c int)           { r.code = c }

type sandbox struct {
	st        *store.InMemoryStore
	h         http.Handler
	offset    time.Duration
	start     time.Time
	nextSweep time.Time
}

func newSandbox(maxMemory, maxBody int64) *sandbox {
	b := &sandbox{}
	b.start = time.Now()
	b.nextSweep = b.start.Add(janitorInterval)
	b.st = store.NewInMemoryStore(store.WithMaxMemory(maxMemory), store.WithClock(b.now))
	router := httpapi.NewRouter(b.st, httpapi.WithInspector(b.st), httpapi.WithPanicRoute())
	b.h = middleware.Recovery(middleware.MaxBodySize(maxBody)(router))
	return b
}

func (b *sandbox) now() time.Time { return time.Now().Add(b.offset) }

// advance проматывает время; уборщик срабатывает ровно на границах минут, а не задним числом.
func (b *sandbox) advance(d time.Duration) {
	target := b.now().Add(d)
	for !target.Before(b.nextSweep) {
		b.offset = time.Until(b.nextSweep)
		b.st.Sweep()
		b.nextSweep = b.nextSweep.Add(janitorInterval)
	}
	b.offset = time.Until(target)
}

func (b *sandbox) request(method, path, body string) map[string]any {
	b.advance(0)
	u, err := url.ParseRequestURI(path)
	if err != nil {
		return map[string]any{"status": 400, "body": err.Error(), "type": "text/plain"}
	}
	rec := &recorder{code: http.StatusOK, hdr: http.Header{}}
	b.h.ServeHTTP(rec, &http.Request{
		Method: method, URL: u, RequestURI: path, Host: "sandbox", Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)),
	})
	return map[string]any{"status": rec.code, "body": rec.body.String(), "type": rec.hdr.Get("Content-Type")}
}

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	js.Global().Set("oredisSandbox", js.FuncOf(func(_ js.Value, a []js.Value) any {
		b := newSandbox(int64(a[0].Int()), int64(a[1].Int()))
		return map[string]any{
			"request": js.FuncOf(func(_ js.Value, a []js.Value) any { return b.request(a[0].String(), a[1].String(), a[2].String()) }),
			"advance": js.FuncOf(func(_ js.Value, a []js.Value) any {
				b.advance(time.Duration(a[0].Float() * float64(time.Millisecond)))
				return nil
			}),
			"now":       js.FuncOf(func(js.Value, []js.Value) any { return float64(b.now().Sub(b.start)) / 1e6 }),
			"nextSweep": js.FuncOf(func(js.Value, []js.Value) any { return float64(b.nextSweep.Sub(b.start)) / 1e6 }),
		}
	}))
	select {}
}
```

На что обратить внимание:

- **`//go:build js && wasm`** в первой строке: обычные `go build ./...` и `go test ./...` этот пакет не замечают.
- **Папка внутри модуля.** Из другого модуля пакеты `internal/` не импортировать.
- **`select {}` в конце `main`.** Если `main` завершится, функции, отданные в JavaScript, перестанут работать.
- **`advance` останавливается на каждой границе минуты** и только там зовёт уборщика. Без этого прыжок на 90 секунд освободил бы и ключ, который истёк на 70-й, а настоящий сервер держит его в памяти до 120-й.
- **Два хранилища не мешают друг другу.** Каждый вызов `oredisSandbox` создаёт новое, поэтому каждая проверка начинается с чистого листа.

Собрать (в PowerShell):

```powershell
$env:GOOS = "js"; $env:GOARCH = "wasm"; go build -trimpath -ldflags="-s -w" -o oredis.wasm ./cmd/wasm; Remove-Item Env:GOOS, Env:GOARCH
```

```powershell
Copy-Item "$(go env GOROOT)/lib/wasm/wasm_exec.js" .
```

`wasm_exec.js` должен быть от той же версии Go, которой собран модуль. Оба файла создаются при сборке, поэтому в git им не место:

```gitignore
*.wasm
wasm_exec.js
```

Проверить можно без браузера. Файл `check.cjs` рядом с ними:

```js
const fs = require("fs");
require("./wasm_exec.js"); // создаёт глобальный класс Go

const go = new Go();
WebAssembly.instantiate(fs.readFileSync("oredis.wasm"), go.importObject).then(({ instance }) => {
  go.run(instance); // не ждём: main() не завершается
  const db = oredisSandbox(0, 1 << 20);
  const show = (method, path, body = "") => {
    const r = db.request(method, path, body);
    console.log(method, path, r.status, r.body);
  };
  show("PUT", "/keys/a", '{"value":"x","ttl_seconds":30}');
  show("GET", "/keys/a");
  db.advance(31_000); // 31 секунда: ключ истёк, но ещё занимает память
  show("GET", "/keys/a");
  show("GET", "/stats");
  db.advance(30_000); // прошла минута: уборщик освободил память
  show("GET", "/stats");
  process.exit(0);
});
```

`node check.cjs` должен напечатать:

```text
PUT /keys/a 204
GET /keys/a 200 {"value":"x"}
GET /keys/a 404 {"error":"key not found"}
GET /stats 200 {"keys":1,"used_bytes":66,"max_bytes":0}
GET /stats 200 {"keys":0,"used_bytes":0,"max_bytes":0}
```

Модуль весит 5,6 МБ, в gzip 1,6 МБ, запускается меньше чем за 0,1 с.

## Шаг 9. `Flush` сквозь `Logging`

Этот шаг нужен только монитору с потоком событий (SSE), но исправление в одну строку и ошибка поучительная.

`Logging` подменяет `ResponseWriter` своей структурой, чтобы запомнить код ответа. Вместе с этим пропадает всё, что умел настоящий: `Flush` возвращает `feature not supported`, событие остаётся в буфере, и клиент ничего не получает. `http.ResponseController` умеет добираться до настоящего `ResponseWriter`, если у обёртки есть метод `Unwrap`.

Правки в `internal/middleware/middleware.go`:

```diff
@@ ... @@
 }

+// Unwrap открывает http.ResponseController доступ к настоящему ResponseWriter: без этого не работает Flush.
+func (rec *responseRecorder) Unwrap() http.ResponseWriter { return rec.ResponseWriter }
+
 func Recovery(next http.Handler) http.Handler {
 	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
```

Новый файл `internal/middleware/logging_test.go`:

```go
package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLogging_KeepsFlush(t *testing.T) {
	h := Logging(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("Flush: %v", err)
		}
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/events", nil))
}
```

Когда поток событий появится, понадобится ещё одно. `Shutdown` ждёт, пока запросы закончатся, а поток не заканчивается сам: в замере остановка висела до таймаута. Поэтому открытые потоки нужно закрывать самим:

```go
done := make(chan struct{})
srv.RegisterOnShutdown(func() { close(done) })

// в обработчике потока:
select {
case <-r.Context().Done(): // клиент ушёл
case <-done: // сервер останавливается
}
```

## Что поправить в README

- **API:** добавить `/stats` и `/entries`; отметить, что `/panic` работает только с `-debug`.
- **Ошибки:** `400 invalid key`, `400 invalid limit value`, `403 cross-origin request rejected`, `404 not found`, `405 method not allowed`, `421 unknown host`. У `400 invalid input data` теперь больше причин, чем «не JSON».
- **Настройки:** четыре новых флага. Фраза «The server listens on `:8080` by default» меняется: по умолчанию сервер виден только с этого же компьютера.
- **Планы:** пункт `/stats` выполнен.
