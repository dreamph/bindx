package bindx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

/* ==========================
   Basic Types
   ========================== */

func TestBind_BasicTypes(t *testing.T) {
	type Config struct {
		Host    string  `bind:"HOST"`
		Port    int     `bind:"PORT"`
		Debug   bool    `bind:"DEBUG"`
		Timeout float64 `bind:"TIMEOUT"`
	}

	src := FromMap(map[string]string{
		"HOST":    "localhost",
		"PORT":    "8080",
		"DEBUG":   "true",
		"TIMEOUT": "30.5",
	})

	var cfg Config
	if err := Bind(&cfg, src); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "Host", cfg.Host, "localhost")
	assertEqual(t, "Port", cfg.Port, 8080)
	assertEqual(t, "Debug", cfg.Debug, true)
	assertEqual(t, "Timeout", cfg.Timeout, 30.5)
}

func TestBind_UnsignedInts(t *testing.T) {
	type Config struct {
		Count   uint   `bind:"COUNT"`
		Size    uint64 `bind:"SIZE"`
		SmallID uint8  `bind:"SMALL_ID"`
	}

	src := FromMap(map[string]string{
		"COUNT":    "100",
		"SIZE":     "9999999999",
		"SMALL_ID": "255",
	})

	var cfg Config
	if err := Bind(&cfg, src); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "Count", cfg.Count, uint(100))
	assertEqual(t, "Size", cfg.Size, uint64(9999999999))
	assertEqual(t, "SmallID", cfg.SmallID, uint8(255))
}

func TestBind_Pointers(t *testing.T) {
	type Config struct {
		Host *string `bind:"HOST"`
		Port *int    `bind:"PORT"`
	}

	src := FromMap(map[string]string{
		"HOST": "localhost",
		"PORT": "8080",
	})

	var cfg Config
	if err := Bind(&cfg, src); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.Host == nil || *cfg.Host != "localhost" {
		t.Errorf("Host = %v, want %q", cfg.Host, "localhost")
	}
	if cfg.Port == nil || *cfg.Port != 8080 {
		t.Errorf("Port = %v, want %d", cfg.Port, 8080)
	}
}

/* ==========================
   Duration & Time
   ========================== */

func TestBind_Duration(t *testing.T) {
	type Config struct {
		Timeout     time.Duration `bind:"TIMEOUT"`
		RetryDelay  time.Duration `bind:"RETRY_DELAY"`
		IdleTimeout time.Duration `bind:"IDLE_TIMEOUT"`
	}

	src := FromMap(map[string]string{
		"TIMEOUT":      "30s",
		"RETRY_DELAY":  "500ms",
		"IDLE_TIMEOUT": "1h30m",
	})

	var cfg Config
	if err := Bind(&cfg, src); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "Timeout", cfg.Timeout, 30*time.Second)
	assertEqual(t, "RetryDelay", cfg.RetryDelay, 500*time.Millisecond)
	assertEqual(t, "IdleTimeout", cfg.IdleTimeout, 90*time.Minute)
}

func TestBind_Time(t *testing.T) {
	type Config struct {
		CreatedAt time.Time `bind:"CREATED_AT"`
		ExpiresAt time.Time `bind:"EXPIRES_AT,format=2006-01-02"`
	}

	src := FromMap(map[string]string{
		"CREATED_AT": "2024-01-15T10:30:00Z",
		"EXPIRES_AT": "2024-12-31",
	})

	var cfg Config
	if err := Bind(&cfg, src); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expectedCreated, _ := time.Parse(time.RFC3339, "2024-01-15T10:30:00Z")
	expectedExpires, _ := time.Parse("2006-01-02", "2024-12-31")

	if !cfg.CreatedAt.Equal(expectedCreated) {
		t.Errorf("CreatedAt = %v, want %v", cfg.CreatedAt, expectedCreated)
	}
	if !cfg.ExpiresAt.Equal(expectedExpires) {
		t.Errorf("ExpiresAt = %v, want %v", cfg.ExpiresAt, expectedExpires)
	}
}

/* ==========================
   TextUnmarshaler
   ========================== */

type LogLevel int

const (
	LevelDebug LogLevel = iota
	LevelInfo
	LevelWarn
	LevelError
)

func (l *LogLevel) UnmarshalText(text []byte) error {
	switch string(text) {
	case "debug":
		*l = LevelDebug
	case "info":
		*l = LevelInfo
	case "warn":
		*l = LevelWarn
	case "error":
		*l = LevelError
	default:
		return errors.New("invalid log level")
	}
	return nil
}

func TestBind_TextUnmarshaler(t *testing.T) {
	type Config struct {
		Level LogLevel `bind:"LEVEL"`
	}

	src := FromMap(map[string]string{"LEVEL": "warn"})

	var cfg Config
	if err := Bind(&cfg, src); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "Level", cfg.Level, LevelWarn)
}

/* ==========================
   Default Values
   ========================== */

func TestBind_DefaultValues(t *testing.T) {
	type Config struct {
		Host string `bind:"HOST,default=localhost"`
		Port int    `bind:"PORT,default=3000"`
	}

	var cfg Config
	if err := Bind(&cfg, FromMap(nil)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "Host", cfg.Host, "localhost")
	assertEqual(t, "Port", cfg.Port, 3000)
}

/* ==========================
   Required & Errors
   ========================== */

func TestBind_Required(t *testing.T) {
	type Config struct {
		Host string `bind:"HOST,required"`
	}

	var cfg Config
	err := Bind(&cfg, FromMap(nil))
	if err == nil {
		t.Fatal("expected error for missing required field")
	}
}

func TestBind_AllErrors(t *testing.T) {
	type Config struct {
		Host string `bind:"HOST,required"`
		Port int    `bind:"PORT,required"`
		Name string `bind:"NAME,required"`
	}

	var cfg Config
	err := Bind(&cfg, WithAllErrors(), FromMap(nil))
	if err == nil {
		t.Fatal("expected error for missing required fields")
	}

	var bindErrs BindErrors
	if !errors.As(err, &bindErrs) {
		t.Fatalf("expected BindErrors, got %T", err)
	}

	assertEqual(t, "error count", len(bindErrs), 3)
}

/* ==========================
   Slices
   ========================== */

func TestBind_Slices(t *testing.T) {
	type Config struct {
		Hosts []string `bind:"HOSTS"`
		Ports []int    `bind:"PORTS"`
	}

	src := FromMap(map[string]string{
		"HOSTS": "a.com,b.com,c.com",
		"PORTS": "80,443,8080",
	})

	var cfg Config
	if err := Bind(&cfg, src); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "Hosts[0]", cfg.Hosts[0], "a.com")
	assertEqual(t, "Ports[1]", cfg.Ports[1], 443)
}

func TestBind_SliceFromMultiSource(t *testing.T) {
	type Config struct {
		Tags []string `bind:"tags"`
	}

	vals := url.Values{"tags": {"go", "rust", "python"}}

	var cfg Config
	if err := Bind(&cfg, FromValues(vals)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "len(Tags)", len(cfg.Tags), 3)
}

/* ==========================
   Aliases
   ========================== */

func TestBind_Aliases(t *testing.T) {
	type Config struct {
		Port int `bind:"PORT|port|Port"`
	}

	var cfg Config
	if err := Bind(&cfg, FromMap(map[string]string{"port": "9000"})); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertEqual(t, "Port", cfg.Port, 9000)
}

/* ==========================
   Validation
   ========================== */

type mockValidator struct{}

func (v mockValidator) Struct(s any) error {
	rv := reflect.ValueOf(s)
	if rv.Kind() == reflect.Ptr {
		rv = rv.Elem()
	}
	rt := rv.Type()

	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		tag := f.Tag.Get("validate")
		if tag == "" {
			continue
		}
		fv := rv.Field(i)
		if err := validateField(f.Name, tag, fv); err != nil {
			return err
		}
	}
	return nil
}

func validateField(name, tag string, fv reflect.Value) error {
	for _, rule := range strings.Split(tag, ",") {
		rule = strings.TrimSpace(rule)
		switch {
		case rule == "required":
			if fv.IsZero() {
				return fmt.Errorf("field %s is required", name)
			}
		case rule == "email":
			s := fv.String()
			if !strings.Contains(s, "@") || !strings.Contains(s, ".") {
				return fmt.Errorf("field %s must be a valid email", name)
			}
		case strings.HasPrefix(rule, "min="):
			min, _ := strconv.Atoi(strings.TrimPrefix(rule, "min="))
			if fv.Kind() == reflect.Int && fv.Int() < int64(min) {
				return fmt.Errorf("field %s must be >= %d", name, min)
			}
		case strings.HasPrefix(rule, "max="):
			max, _ := strconv.Atoi(strings.TrimPrefix(rule, "max="))
			if fv.Kind() == reflect.Int && fv.Int() > int64(max) {
				return fmt.Errorf("field %s must be <= %d", name, max)
			}
		case strings.HasPrefix(rule, "oneof="):
			allowed := strings.Split(strings.TrimPrefix(rule, "oneof="), " ")
			s := fmt.Sprint(fv.Interface())
			found := false
			for _, a := range allowed {
				if s == a {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("field %s must be one of %v", name, allowed)
			}
		}
	}
	return nil
}

func init() {
	SetValidator(mockValidator{})
}

func TestBind_WithValidate(t *testing.T) {
	type Config struct {
		Port int `bind:"PORT" validate:"min=1,max=65535"`
	}

	// Valid
	var cfg Config
	err := Bind(&cfg, WithValidate(), FromMap(map[string]string{"PORT": "8080"}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Invalid - below min
	var cfg2 Config
	err = Bind(&cfg2, WithValidate(), FromMap(map[string]string{"PORT": "0"}))
	if err == nil {
		t.Error("expected validation error")
	}
}

func TestBind_WithoutValidate(t *testing.T) {
	type Config struct {
		Port int `bind:"PORT" validate:"min=1000"`
	}

	// Without WithValidate(), validation should not run
	var cfg Config
	err := Bind(&cfg, FromMap(map[string]string{"PORT": "80"}))
	if err != nil {
		t.Errorf("expected no error without WithValidate, got %v", err)
	}
}

/* ==========================
   Nested Structs
   ========================== */

func TestBind_NestedStruct(t *testing.T) {
	type Database struct {
		Host string `bind:"HOST"`
		Port int    `bind:"PORT"`
	}

	type Config struct {
		DB Database `bind:"DB"`
	}

	src := FromMap(map[string]string{
		"DB_HOST": "localhost",
		"DB_PORT": "5432",
	})

	var cfg Config
	if err := Bind(&cfg, WithNestPrefix(), src); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "DB.Host", cfg.DB.Host, "localhost")
	assertEqual(t, "DB.Port", cfg.DB.Port, 5432)
}

/* ==========================
   Options
   ========================== */

func TestBind_Prefix(t *testing.T) {
	type Config struct {
		Host string `bind:"HOST"`
		Port int    `bind:"PORT"`
	}

	src := FromMap(map[string]string{
		"APP_HOST": "localhost",
		"APP_PORT": "8080",
	})

	var cfg Config
	if err := Bind(&cfg, WithPrefix("APP_"), src); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "Host", cfg.Host, "localhost")
	assertEqual(t, "Port", cfg.Port, 8080)
}

func TestBind_IgnoreCase(t *testing.T) {
	type Config struct {
		Host string `bind:"HOST"`
	}

	src := FromMap(map[string]string{"host": "localhost"})

	var cfg Config
	if err := Bind(&cfg, WithIgnoreCase(), src); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "Host", cfg.Host, "localhost")
}

func TestBind_Hook(t *testing.T) {
	type Config struct {
		Host string `bind:"HOST"`
		Port int    `bind:"PORT"`
	}

	var boundFields []string
	src := FromMap(map[string]string{"HOST": "localhost", "PORT": "8080"})

	var cfg Config
	err := Bind(&cfg,
		WithHook(func(field, key string, value any, sensitive bool) {
			boundFields = append(boundFields, field)
		}),
		src,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "bound fields count", len(boundFields), 2)
}

func TestBind_CustomTag(t *testing.T) {
	type Config struct {
		Host string `env:"HOST"`
	}

	src := FromMap(map[string]string{"HOST": "localhost"})

	var cfg Config
	if err := Bind(&cfg, WithTag("env"), src); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "Host", cfg.Host, "localhost")
}

/* ==========================
   Sources
   ========================== */

func TestBind_FromEnv(t *testing.T) {
	os.Setenv("TEST_HOST", "envhost")
	defer os.Unsetenv("TEST_HOST")

	type Config struct {
		Host string `bind:"HOST"`
	}

	var cfg Config
	if err := Bind(&cfg, FromEnv("TEST_")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "Host", cfg.Host, "envhost")
}

func TestBind_FromJSON(t *testing.T) {
	jsonData := `{"host": "jsonhost", "port": 6000}`

	src, err := FromJSON([]byte(jsonData))
	if err != nil {
		t.Fatalf("FromJSON error: %v", err)
	}

	type Config struct {
		Host string `bind:"host"`
		Port int    `bind:"port"`
	}

	var cfg Config
	if err := Bind(&cfg, src); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "Host", cfg.Host, "jsonhost")
	assertEqual(t, "Port", cfg.Port, 6000)
}

func TestBind_MultipleSources(t *testing.T) {
	type Config struct {
		Host string `bind:"HOST"`
		Port int    `bind:"PORT"`
	}

	src1 := FromMap(map[string]string{"HOST": "default", "PORT": "3000"})
	src2 := FromMap(map[string]string{"HOST": "override"})

	var cfg Config
	if err := Bind(&cfg, src1, src2); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertEqual(t, "Host", cfg.Host, "override")
	assertEqual(t, "Port", cfg.Port, 3000)
}

/* ==========================
   Watch
   ========================== */

func TestWatch(t *testing.T) {
	type Config struct {
		Value string `bind:"VALUE"`
	}

	src := FromMap(map[string]string{"VALUE": "test"})

	var cfg Config
	var callCount int

	watcher := Watch(&cfg, 10*time.Millisecond, func(err error) {
		callCount++
	}, src)

	ctx, cancel := context.WithCancel(context.Background())
	watcher.Start(ctx)
	time.Sleep(50 * time.Millisecond)
	cancel()
	watcher.Stop()

	if callCount == 0 {
		t.Error("expected onChange to be called")
	}
}

/* ==========================
   Error Cases
   ========================== */

func TestBind_NilDst(t *testing.T) {
	err := Bind[struct{}](nil)
	if err == nil {
		t.Fatal("expected error for nil dst")
	}
}

func TestBindErrors_String(t *testing.T) {
	errs := BindErrors{
		{Field: "Host", Key: "HOST", Err: errors.New("required")},
		{Field: "Port", Key: "PORT", Err: errors.New("required")},
	}

	s := errs.Error()
	if !strings.Contains(s, "2 binding errors") {
		t.Error("expected error count in message")
	}
}

/* ==========================
   Benchmarks
   ========================== */

func BenchmarkBind_Simple(b *testing.B) {
	type Config struct {
		Host string `bind:"HOST"`
		Port int    `bind:"PORT"`
	}

	src := FromMap(map[string]string{"HOST": "localhost", "PORT": "8080"})

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var cfg Config
		_ = Bind(&cfg, src)
	}
}

func BenchmarkBind_WithValidation(b *testing.B) {
	type Config struct {
		Port int `bind:"PORT" validate:"min=1,max=65535"`
	}

	src := FromMap(map[string]string{"PORT": "8080"})

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var cfg Config
		_ = Bind(&cfg, WithValidate(), src)
	}
}

/* ==========================
   Helpers
   ========================== */

func assertEqual[T comparable](t *testing.T, name string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

// Compile-time checks
var (
	_ Source = mapSource{}
	_ Source = envSource{}
	_ Arg    = Option(nil)
	_ Arg    = mapSource{}
	_ Arg    = envSource{}
	_ json.Marshaler
)
