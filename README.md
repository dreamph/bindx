# bindx

A fast, reflection-based struct binder for Go with cached metadata, validation, and multiple source support.

[![Go Reference](https://pkg.go.dev/badge/github.com/yourname/bindx.svg)](https://pkg.go.dev/github.com/yourname/bindx)
[![Go Report Card](https://goreportcard.com/badge/github.com/yourname/bindx)](https://goreportcard.com/report/github.com/yourname/bindx)

## Features

- **Multiple Sources** — Bind from env vars, maps, URL query, JSON, or custom sources
- **Type Support** — string, int, uint, float, bool, time.Duration, time.Time, slices, TextUnmarshaler
- **Validation** — min/max, pattern (regex), oneof constraints
- **Nested Structs** — Auto-prefix support for hierarchical configs
- **Aliases** — Fallback keys for flexible naming
- **Sensitive Fields** — Mask values in logs
- **Watch & Reload** — Periodic rebinding for dynamic config
- **Fast** — Cached reflection metadata, ~360-460 ns/op for simple structs

## Installation

```bash
go get github.com/yourname/bindx
```

## Quick Start

```go
package main

import (
    "fmt"
    "log"
    "time"

    "github.com/yourname/bindx"
)

type Config struct {
    Host    string        `bind:"HOST,default=localhost"`
    Port    int           `bind:"PORT,default=8080"`
    Debug   bool          `bind:"DEBUG"`
    Timeout time.Duration `bind:"TIMEOUT,default=30s"`
}

func main() {
    var cfg Config
    if err := bindx.Bind(&cfg, bindx.FromEnv("")); err != nil {
        log.Fatal(err)
    }
    fmt.Printf("Server: %s:%d\n", cfg.Host, cfg.Port)
}
```

Options and sources are mixed in a single variadic call:

```go
bindx.Bind(&cfg,
    bindx.WithPrefix("APP_"),
    bindx.WithNestPrefix(),
    bindx.WithValidate(),
    bindx.FromEnv(""),
)
```

## Tag Syntax

```
`bind:"KEY|alias1|alias2,option1,option2=value"`
```

| Option | Description | Example |
|--------|-------------|---------|
| `required` | Field must have a value from source | `bind:"API_KEY,required"` |
| `default=` | Default value if not found | `bind:"PORT,default=3000"` |
| `sensitive` | Mask value in hook callbacks | `bind:"PASSWORD,sensitive"` |
| `omitempty` | Don't override if source empty | `bind:"HOST,omitempty"` |
| `format=` | Time parse format | `bind:"DATE,format=2006-01-02"` |

For validation, use the separate `validate` tag with [go-playground/validator](https://github.com/go-playground/validator).

## Supported Types

```go
type Config struct {
    // Basic types
    Host    string  `bind:"HOST"`
    Port    int     `bind:"PORT"`
    Count   uint    `bind:"COUNT"`
    Rate    float64 `bind:"RATE"`
    Debug   bool    `bind:"DEBUG"`

    // Pointers (nil if not set)
    MaxConn *int `bind:"MAX_CONN"`

    // Duration
    Timeout time.Duration `bind:"TIMEOUT"` // "30s", "1h30m"

    // Time (RFC3339 by default)
    CreatedAt time.Time `bind:"CREATED_AT"`
    ExpiresAt time.Time `bind:"EXPIRES_AT,format=2006-01-02"`

    // Slices (comma-separated or multi-value)
    Hosts []string `bind:"HOSTS"` // "a.com,b.com,c.com"
    Ports []int    `bind:"PORTS"` // "80,443,8080"

    // Custom types implementing encoding.TextUnmarshaler
    Level LogLevel `bind:"LEVEL"`
}
```

## Sources

### Environment Variables

```go
// All env vars
bindx.Bind(&cfg, bindx.FromEnv(""))

// With prefix: APP_HOST, APP_PORT, etc.
bindx.Bind(&cfg, bindx.FromEnv("APP_"))
```

### Maps

```go
src := bindx.FromMap(map[string]string{
    "HOST": "localhost",
    "PORT": "8080",
})
bindx.Bind(&cfg, src)
```

### URL Query / Form Values

```go
values := url.Values{
    "page":  {"1"},
    "limit": {"10"},
    "tags":  {"go", "rust", "python"}, // slice support
}
bindx.Bind(&cfg, bindx.FromValues(values))
```

### JSON

```go
jsonData := `{
    "host": "localhost",
    "port": 8080,
    "database": {
        "name": "mydb",
        "pool_size": 10
    }
}`

src, _ := bindx.FromJSON([]byte(jsonData))

type Config struct {
    Host     string `bind:"host"`
    Port     int    `bind:"port"`
    DBName   string `bind:"database.name"`      // dot notation
    PoolSize int    `bind:"database.pool_size"`
}

bindx.Bind(&cfg, src)
```

### Multiple Sources (Layered Config)

Later sources override earlier ones:

```go
bindx.Bind(&cfg,
    bindx.FromJSON(defaultsJSON),  // defaults
    bindx.FromEnv("APP_"),         // env overrides
    bindx.FromMap(flagOverrides),  // CLI flags override all
)
```

## Options

### Custom Tag Name

```go
type Config struct {
    Host string `env:"HOST"`
}

bindx.Bind(&cfg, bindx.WithTag("env"), bindx.FromEnv(""))
```

### Global Prefix

```go
// Looks up APP_HOST, APP_PORT instead of HOST, PORT
bindx.Bind(&cfg, bindx.WithPrefix("APP_"), bindx.FromEnv(""))
```

### Case Insensitive

```go
// Matches HOST, host, Host, etc.
bindx.Bind(&cfg, bindx.WithIgnoreCase(), src)
```

### Accumulate All Errors

```go
err := bindx.Bind(&cfg, bindx.WithAllErrors(), src)

if errs, ok := err.(bindx.BindErrors); ok {
    for _, e := range errs {
        log.Printf("Field %s: %v", e.Field, e.Err)
    }
}
```

### Hook (Logging/Debugging)

```go
bindx.Bind(&cfg,
    bindx.WithHook(func(field, key string, value any, sensitive bool) {
        if sensitive {
            log.Printf("Bound %s = [REDACTED]", key)
        } else {
            log.Printf("Bound %s = %v", key, value)
        }
    }),
    src,
)
```

## Nested Structs

### Auto-Prefix (Recommended)

```go
type Database struct {
    Host     string `bind:"HOST"`
    Port     int    `bind:"PORT"`
    Password string `bind:"PASSWORD,sensitive"`
}

type Config struct {
    DB    Database `bind:"DB"`    // → DB_HOST, DB_PORT, DB_PASSWORD
    Cache Database `bind:"CACHE"` // → CACHE_HOST, CACHE_PORT, CACHE_PASSWORD
}

bindx.Bind(&cfg, bindx.WithNestPrefix(), bindx.FromEnv(""))
```

### Embedded (Flatten)

```go
type Database struct {
    DBHost string `bind:"DB_HOST"`
    DBPort int    `bind:"DB_PORT"`
}

type Config struct {
    Database // embedded, fields are flattened
    AppName string `bind:"APP_NAME"`
}

bindx.Bind(&cfg, bindx.FromEnv(""))
```

## Validation

bindx integrates with [go-playground/validator](https://github.com/go-playground/validator). Use `validate` tag and `WithValidate()` option.

### Setup

```go
import "github.com/go-playground/validator/v10"

func init() {
    bindx.SetValidator(validator.New())
}
```

### Usage

```go
type Config struct {
    Port     int    `bind:"PORT" validate:"min=1,max=65535"`
    Email    string `bind:"EMAIL" validate:"required,email"`
    Env      string `bind:"ENV" validate:"oneof=dev staging prod"`
}

var cfg Config
err := bindx.Bind(&cfg,
    bindx.WithValidate(),
    bindx.FromEnv(""),
)
```

Without `WithValidate()`, validation tags are ignored.

## Aliases

Try multiple keys in order:

```go
type Config struct {
    // Tries: DATABASE_URL, DB_URL, DB_CONNECTION_STRING
    DatabaseURL string `bind:"DATABASE_URL|DB_URL|DB_CONNECTION_STRING"`
}
```

## Watch & Reload

Periodically rebind configuration:

```go
var cfg Config

watcher := bindx.Watch(
    &cfg,
    []bindx.Source{bindx.FromEnv("")},
    nil, // options
    30*time.Second,
    func(err error) {
        if err != nil {
            log.Printf("Config reload error: %v", err)
        } else {
            log.Println("Config reloaded")
        }
    },
)

ctx, cancel := context.WithCancel(context.Background())
watcher.Start(ctx)

// ... later
watcher.Stop()
```

## Generate Struct from Environment

Bootstrap your config struct:

```go
code := bindx.GenerateStruct("Config", "APP_")
fmt.Println(code)
```

Output:

```go
type Config struct {
    Host    string `bind:"HOST"`
    Port    int    `bind:"PORT"`
    Debug   bool   `bind:"DEBUG"`
    Timeout time.Duration `bind:"TIMEOUT"`
}
```

## Custom TextUnmarshaler

```go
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
        return fmt.Errorf("invalid log level: %s", text)
    }
    return nil
}

type Config struct {
    Level LogLevel `bind:"LOG_LEVEL,default=info"`
}
```

## Custom Source

Implement the `Source` interface:

```go
type Source interface {
    Get(key string) (string, bool)
}

// For slice support, also implement MultiSource:
type MultiSource interface {
    Source
    GetAll(key string) []string
}
```

Example: Redis source

```go
type redisSource struct {
    client *redis.Client
    prefix string
}

func (s *redisSource) Get(key string) (string, bool) {
    val, err := s.client.Get(ctx, s.prefix+key).Result()
    if err != nil {
        return "", false
    }
    return val, true
}

bindx.Bind(&cfg, &redisSource{client: rdb, prefix: "config:"})
```

## Performance

Benchmark results (Intel Xeon @ 2.60GHz):

| Benchmark | Time | Allocations |
|-----------|------|-------------|
| Simple struct (4 fields) | 461 ns/op | 2 allocs/op |
| All strings (fast path) | 357 ns/op | 2 allocs/op |
| With validation | 4.67 µs/op | 48 allocs/op |

Reflection metadata is cached per struct type, so repeated bindings are fast.

## Error Handling

```go
err := bindx.Bind(&cfg, bindx.WithValidate(), src)

// Single binding error
var bindErr bindx.BindError
if errors.As(err, &bindErr) {
    fmt.Printf("Field: %s, Key: %s, Error: %v\n", 
        bindErr.Field, bindErr.Key, bindErr.Err)
}

// Multiple binding errors (with WithAllErrors)
var bindErrs bindx.BindErrors
if errors.As(err, &bindErrs) {
    for _, e := range bindErrs {
        fmt.Printf("- %s: %v\n", e.Field, e.Err)
    }
}

// Validation errors (from go-playground/validator)
var valErrs validator.ValidationErrors
if errors.As(err, &valErrs) {
    for _, e := range valErrs {
        fmt.Printf("Field %s failed on %s\n", e.Field(), e.Tag())
    }
}
```

## Complete Example

```go
package main

import (
    "log"
    "time"

    "github.com/go-playground/validator/v10"
    "github.com/yourname/bindx"
)

func init() {
    bindx.SetValidator(validator.New())
}

type DatabaseConfig struct {
    Host     string `bind:"HOST,default=localhost"`
    Port     int    `bind:"PORT,default=5432" validate:"min=1,max=65535"`
    Name     string `bind:"NAME" validate:"required"`
    User     string `bind:"USER" validate:"required"`
    Password string `bind:"PASSWORD,sensitive" validate:"required"`
    PoolSize int    `bind:"POOL_SIZE,default=10" validate:"min=1,max=100"`
}

type Config struct {
    Env      string         `bind:"ENV,default=development" validate:"oneof=development staging production"`
    LogLevel string         `bind:"LOG_LEVEL,default=info" validate:"oneof=debug info warn error"`
    DB       DatabaseConfig `bind:"DB"`
    
    ServerHost   string        `bind:"SERVER_HOST,default=0.0.0.0"`
    ServerPort   int           `bind:"SERVER_PORT,default=8080" validate:"min=1,max=65535"`
    ReadTimeout  time.Duration `bind:"READ_TIMEOUT,default=30s"`
    WriteTimeout time.Duration `bind:"WRITE_TIMEOUT,default=30s"`
}

func main() {
    var cfg Config

    err := bindx.Bind(&cfg,
        bindx.WithNestPrefix(),
        bindx.WithAllErrors(),
        bindx.WithValidate(),
        bindx.WithHook(func(field, key string, value any, sensitive bool) {
            if sensitive {
                log.Printf("Config: %s = [REDACTED]", key)
            } else {
                log.Printf("Config: %s = %v", key, value)
            }
        }),
        bindx.FromEnv(""),
    )
    if err != nil {
        log.Fatalf("Failed to load config: %v", err)
    }

    log.Printf("Starting %s server on %s:%d", cfg.Env, cfg.ServerHost, cfg.ServerPort)
}
```

## License

MIT License - see [LICENSE](LICENSE) for details.
