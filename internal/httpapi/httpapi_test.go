package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pickIQ/oredis/internal/middleware"
	"github.com/pickIQ/oredis/internal/store"
)

type getResult struct {
	value  valueResponse
	status int
}

func TestHttpHandler_Get(t *testing.T) {
	tests := []struct {
		name       string
		setBefore  bool
		sleepAfter time.Duration
		key        string
		value      string
		ttl        time.Duration
		want       getResult
	}{
		{
			name:      "ключ существует",
			setBefore: true,
			key:       "existingKey",
			value:     "bar",
			want:      getResult{status: http.StatusOK, value: valueResponse{Value: "bar"}},
		},
		{
			name: "ключ не существует",
			key:  "notFound",
			want: getResult{status: http.StatusNotFound},
		},
		{
			name:       "ключ существует, но ttl истек",
			setBefore:  true,
			ttl:        3 * time.Millisecond,
			sleepAfter: 4 * time.Millisecond,
			key:        "expiredTTL",
			value:      "expiredTTLVal",
			want:       getResult{status: http.StatusNotFound},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := store.NewInMemoryStore()

			router := NewRouter(st)

			if tt.setBefore {
				if err := st.Set(tt.key, tt.value, tt.ttl); err != nil {
					t.Fatalf("Set(%s) unexpected error: %v", tt.key, err)
				}
			}

			if tt.sleepAfter > 0 {
				time.Sleep(tt.sleepAfter)
			}

			req := httptest.NewRequest(http.MethodGet, "/keys/"+tt.key, nil)
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, req)

			if rec.Code != tt.want.status {
				t.Errorf("status = %d, want %d", rec.Code, tt.want.status)
			}

			if tt.want.status == http.StatusOK {
				var got valueResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Fatalf("failed to parse response body: %v", err)
				}

				if got != tt.want.value {
					t.Errorf("body = %+v, want %+v", got, tt.want.value)
				}
			}
		})
	}
}

func TestHttpHandler_Put(t *testing.T) {

	tests := []struct {
		name        string
		getAfter    bool
		invalidBody bool
		key         string
		value       string
		ttl         int
		want        int
	}{
		{
			name:     "валидный JSON c value",
			getAfter: true,
			key:      "existingKey",
			value:    "existingValue",
			ttl:      0,
			want:     http.StatusNoContent,
		},
		{
			name:  "валидный JSON c TTL",
			key:   "existingKey2",
			value: "existingValue2",
			ttl:   30,
			want:  http.StatusNoContent,
		},
		{
			name:        "невалидный JSON",
			invalidBody: true,
			key:         "notExistingKey",
			value:       "notExistingValue",
			ttl:         45,
			want:        http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := store.NewInMemoryStore()
			router := NewRouter(st)
			var body io.Reader

			if tt.invalidBody {
				body = strings.NewReader(`{"value":"hellttl_seconds":30}`)
			} else {
				body = strings.NewReader(fmt.Sprintf(`{"value":%q,"ttl_seconds":%d}`, tt.value, tt.ttl))
			}

			req := httptest.NewRequest(http.MethodPut, "/keys/"+tt.key, body)
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, req)

			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}

			if tt.getAfter {
				if _, found := st.Get(tt.key); !found {
					t.Errorf("after getAfter, want %v,  found = %v ", tt.value, found)
				}
			}
		})
	}

}

func TestHttpHandler_Delete(t *testing.T) {
	tests := []struct {
		name      string
		setBefore bool
		getAfter  bool
		key       string
		want      int
	}{
		{
			name:      "ключ существует",
			setBefore: true,
			getAfter:  true,
			key:       "existingKey",
			want:      http.StatusNoContent,
		},
		{
			name: "ключ не существует",
			key:  "notExistingKey",
			want: http.StatusNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := store.NewInMemoryStore()
			router := NewRouter(st)

			if tt.setBefore {
				if err := st.Set(tt.key, "some value", 0); err != nil {
					t.Fatalf("Set(%s) unexpected error: %v", tt.key, err)
				}
			}
			req := httptest.NewRequest(http.MethodDelete, "/keys/"+tt.key, nil)
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, req)

			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}

			if tt.getAfter {
				if _, found := st.Get(tt.key); found {
					t.Errorf("after getAfter, want %v,  found = %v ", false, found)
				}
			}

		})
	}
}

func TestHttpHandler_GetAll(t *testing.T) {
	tests := []struct {
		name       string
		set        map[string]string
		setExpired map[string]string
		query      string
		wantStatus int
		want       map[string]string
	}{
		{
			name:       "пустой стор",
			wantStatus: http.StatusOK,
			want:       map[string]string{},
		},
		{
			name:       "несколько ключей",
			set:        map[string]string{"foo": "bar", "baz": "qux"},
			wantStatus: http.StatusOK,
			want:       map[string]string{"foo": "bar", "baz": "qux"},
		},
		{
			name:       "просроченные скрыты по умолчанию",
			set:        map[string]string{"foo": "bar"},
			setExpired: map[string]string{"old": "val"},
			wantStatus: http.StatusOK,
			want:       map[string]string{"foo": "bar"},
		},
		{
			name:       "include_expired=true показывает просроченные",
			set:        map[string]string{"foo": "bar"},
			setExpired: map[string]string{"old": "val"},
			query:      "?include_expired=true",
			wantStatus: http.StatusOK,
			want:       map[string]string{"foo": "bar", "old": "val"},
		},
		{
			name:       "include_expired=false скрывает просроченные",
			set:        map[string]string{"foo": "bar"},
			setExpired: map[string]string{"old": "val"},
			query:      "?include_expired=false",
			wantStatus: http.StatusOK,
			want:       map[string]string{"foo": "bar"},
		},
		{
			name:       "невалидное значение include_expired",
			query:      "?include_expired=maybe",
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := store.NewInMemoryStore()
			router := NewRouter(st)

			for k, v := range tt.set {
				if err := st.Set(k, v, 0); err != nil {
					t.Fatalf("Set(%s) unexpected error: %v", k, err)
				}
			}
			for k, v := range tt.setExpired {
				if err := st.Set(k, v, time.Millisecond); err != nil {
					t.Fatalf("Set(%s) unexpected error: %v", k, err)
				}
			}
			if len(tt.setExpired) > 0 {
				time.Sleep(5 * time.Millisecond)
			}

			req := httptest.NewRequest(http.MethodGet, "/keys"+tt.query, nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantStatus != http.StatusOK {
				return
			}

			var got map[string]string
			if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("body = %v, want %v", got, tt.want)
			}
			for k, v := range tt.want {
				if got[k] != v {
					t.Errorf("body[%q] = %q, want %q", k, got[k], v)
				}
			}
		})
	}
}

type errorBody struct {
	Error string `json:"error"`
}

func TestHttpHandler_Put_Limits(t *testing.T) {
	// Размер записи "<однобуквенный ключ>" → "hello": 1 + 5 + 64 = 70 байт.
	const hello = 70
	const helloBody = `{"value":"hello"}`

	tests := []struct {
		name       string
		maxMemory  int64 // 0 — без лимита памяти
		maxBody    int64 // 0 — без middleware.MaxBodySize
		preset     map[string]string
		key        string
		body       string
		wantStatus int
		wantError  string // ожидаемый текст ошибки; "" — ответ без тела (204)
		wantStored bool   // должен ли ключ оказаться в сторе после запроса
	}{
		{
			name:       "запись в пределах лимита",
			maxMemory:  2 * hello,
			preset:     map[string]string{"a": "hello"},
			key:        "b",
			body:       helloBody,
			wantStatus: http.StatusNoContent,
			wantStored: true,
		},
		{
			name:       "лимит памяти исчерпан",
			maxMemory:  2 * hello,
			preset:     map[string]string{"a": "hello", "b": "hello"},
			key:        "c",
			body:       helloBody,
			wantStatus: http.StatusInsufficientStorage,
			wantError:  "memory limit reached",
		},
		{
			name:       "перезапись меньшим значением при полном сторе",
			maxMemory:  2 * hello,
			preset:     map[string]string{"a": "hello", "b": "hello"},
			key:        "a",
			body:       `{"value":"hi"}`,
			wantStatus: http.StatusNoContent,
			wantStored: true,
		},
		{
			name:       "значение больше всего лимита",
			maxMemory:  hello,
			key:        "a",
			body:       `{"value":"hello!"}`,
			wantStatus: http.StatusRequestEntityTooLarge,
			wantError:  "value too large",
		},
		{
			name:       "тело больше MaxBodySize",
			maxBody:    16,
			key:        "a",
			body:       `{"value":"` + strings.Repeat("x", 100) + `"}`,
			wantStatus: http.StatusRequestEntityTooLarge,
			wantError:  "request body too large",
		},
		{
			name:       "тело ровно MaxBodySize",
			maxBody:    int64(len(helloBody)),
			key:        "a",
			body:       helloBody,
			wantStatus: http.StatusNoContent,
			wantStored: true,
		},
		{
			name:       "битый JSON при включённом MaxBodySize — это 400, а не 413",
			maxBody:    1024,
			key:        "a",
			body:       `{"value":`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid input data",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := store.NewInMemoryStore(store.WithMaxMemory(tt.maxMemory))
			for k, v := range tt.preset {
				if err := st.Set(k, v, 0); err != nil {
					t.Fatalf("preset Set(%q) unexpected error: %v", k, err)
				}
			}

			var handler http.Handler = NewRouter(st)
			if tt.maxBody > 0 {
				handler = middleware.MaxBodySize(tt.maxBody)(handler)
			}

			req := httptest.NewRequest(http.MethodPut, "/keys/"+tt.key, strings.NewReader(tt.body))
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tt.wantStatus, rec.Body.String())
			}

			if tt.wantError != "" {
				raw := rec.Body.String()
				dec := json.NewDecoder(strings.NewReader(raw))

				var got errorBody
				if err := dec.Decode(&got); err != nil {
					t.Fatalf("decode error body %q: %v", raw, err)
				}
				if got.Error != tt.wantError {
					t.Errorf("error = %q, want %q", got.Error, tt.wantError)
				}
				// Ответ должен содержать ровно один JSON-объект. Если хендлер забыл return
				// после первого response.Error, второй объект допишется следом.
				var extra json.RawMessage
				if err := dec.Decode(&extra); err != io.EOF {
					t.Errorf("response has extra data after the first JSON object: %q", raw)
				}
			}

			_, found := st.Get(tt.key)
			if found != tt.wantStored {
				t.Errorf("key %q stored = %v, want %v", tt.key, found, tt.wantStored)
			}
		})
	}
}
