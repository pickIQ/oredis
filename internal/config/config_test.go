package config

import (
	"strings"
	"testing"
)

func TestEnvInt64(t *testing.T) {
	const env = "OREDIS_TEST_INT64"

	tests := []struct {
		name    string
		value   string
		def     int64
		want    int64
		wantErr bool
	}{
		{name: "переменная не задана — дефолт", value: "", def: 42, want: 42},
		{name: "обычное число", value: "1048576", want: 1048576},
		{name: "ноль", value: "0", def: 42, want: 0},
		// envInt64 только парсит; отрицательные значения отклоняет валидация в Load.
		{name: "отрицательное число парсится", value: "-5", want: -5},
		{name: "не число", value: "abc", wantErr: true},
		{name: "пробелы не допускаются", value: " 12", wantErr: true},
		{name: "переполнение int64", value: "9223372036854775808", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(env, tt.value)

			got, err := envInt64(env, tt.def)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("envInt64() = %d, want error", got)
				}
				if !strings.Contains(err.Error(), env) {
					t.Errorf("error %q should mention variable name %s", err, env)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("envInt64() = %d, want %d", got, tt.want)
			}
		})
	}
}
