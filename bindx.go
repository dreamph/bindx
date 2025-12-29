// Package bindx is a small reflection-based binder with cached metadata.
// It maps string key/value "sources" (env, map, query, etc.) into struct fields
// using struct tags, with minimal allocations.
package bindx

import (
	"context"
	"encoding"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
)

/* ==========================
   Public API
   ========================== */

// Source represents any key/value provider (map, env, URL query, headers, ...).
type Source interface {
	// Get returns (value, true) if key exists, otherwise ("", false).
	Get(key string) (string, bool)
}

// MultiSource extends Source to return all values for a key (for slices).
type MultiSource interface {
	Source
	// GetAll returns all values for a key, or nil if not found.
	GetAll(key string) []string
}

// Arg represents either an Option or a Source.
type Arg interface {
	bindArg()
}

// Make Option implement Arg
type Option func(*config)

func (Option) bindArg() {}

// sourceArg wraps Source to implement Arg
type sourceArg struct{ Source }

func (sourceArg) bindArg() {}

// S wraps a Source as an Arg for use in Bind.
// Example: bindx.Bind(&cfg, bindx.WithPrefix("APP_"), bindx.S(mySource))
func S(src Source) Arg {
	return sourceArg{src}
}

// Bind fills dst (struct pointer) from sources with options.
// Arguments can be Options or Sources (wrapped with S() or use built-in sources).
func Bind[T any](dst *T, args ...Arg) error {
	return bindAny(dst, args)
}

// BindValue is a non-generic version for when you have "any".
func BindValue(dst any, args ...Arg) error {
	return bindAny(dst, args)
}

/* ==========================
   Options
   ========================== */

// WithTag sets the struct tag name to read keys from (default: "bind").
func WithTag(tag string) Option {
	return func(c *config) { c.tagName = tag }
}

// WithDecoder sets a custom Decoder implementation.
func WithDecoder(dec Decoder) Option {
	return func(c *config) { c.decoder = dec }
}

// WithAllErrors collects all errors instead of failing on first.
func WithAllErrors() Option {
	return func(c *config) { c.allErrors = true }
}

// WithPrefix adds a prefix to all keys looked up from sources.
// E.g., WithPrefix("APP_") + field key "PORT" → looks up "APP_PORT".
func WithPrefix(prefix string) Option {
	return func(c *config) { c.prefix = prefix }
}

// WithIgnoreCase enables case-insensitive key matching.
func WithIgnoreCase() Option {
	return func(c *config) { c.ignoreCase = true }
}

// Hook is called after each field is successfully bound.
type Hook func(field string, key string, value any, sensitive bool)

// WithHook registers a callback for each successful binding.
// Useful for logging or debugging. The sensitive flag indicates if the field is marked sensitive.
func WithHook(hook Hook) Option {
	return func(c *config) { c.hook = hook }
}

// WithNestPrefix enables automatic prefix for nested structs.
// E.g., field tagged `bind:"DB"` with nested field `bind:"HOST"` → "DB_HOST".
func WithNestPrefix() Option {
	return func(c *config) { c.nestPrefix = true }
}

// WithValidate enables struct validation after binding.
// Requires SetValidator() to be called first.
func WithValidate() Option {
	return func(c *config) { c.validate = true }
}

/* ==========================
   Errors
   ========================== */

// BindError represents a single field binding error.
type BindError struct {
	Field string
	Key   string
	Err   error
}

func (e BindError) Error() string {
	return fmt.Sprintf("field %s (key %q): %v", e.Field, e.Key, e.Err)
}

func (e BindError) Unwrap() error {
	return e.Err
}

// BindErrors is a collection of binding errors.
type BindErrors []BindError

func (e BindErrors) Error() string {
	if len(e) == 0 {
		return "no errors"
	}
	if len(e) == 1 {
		return e[0].Error()
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("%d binding errors:\n", len(e)))
	for i, err := range e {
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString("  - ")
		sb.WriteString(err.Error())
	}
	return sb.String()
}

/* ==========================
   Config & Core Binding
   ========================== */

type config struct {
	tagName    string
	decoder    Decoder
	allErrors  bool
	prefix     string
	ignoreCase bool
	hook       Hook
	nestPrefix bool
	validate   bool
}

func defaultConfig() config {
	return config{
		tagName: "bind",
		decoder: &defaultDecoder{},
	}
}

func bindAny(dst any, args []Arg) error {
	if dst == nil {
		return fmt.Errorf("bindx: dst is nil")
	}

	rv := reflect.ValueOf(dst)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("bindx: dst must be non-nil pointer")
	}
	rv = rv.Elem()
	rt := rv.Type()

	if rt.Kind() != reflect.Struct {
		return fmt.Errorf("bindx: dst must point to struct, got %s", rt.Kind())
	}

	// Parse args into options and sources
	cfg := defaultConfig()
	var sources []Source

	for _, arg := range args {
		if arg == nil {
			continue
		}
		switch v := arg.(type) {
		case Option:
			v(&cfg)
		case sourceArg:
			sources = append(sources, v.Source)
		case Source:
			// Types like mapSource, envSource etc implement both Arg and Source
			sources = append(sources, v)
		}
	}

	// Wrap sources for case-insensitive matching if needed
	if cfg.ignoreCase {
		wrapped := make([]Source, len(sources))
		for i, src := range sources {
			if src != nil {
				wrapped[i] = &caseInsensitiveSource{src}
			}
		}
		sources = wrapped
	}

	meta := getMeta(rt, cfg.tagName, cfg.nestPrefix)
	if err := bindFields(rv, meta, sources, &cfg, cfg.prefix); err != nil {
		return err
	}

	// Validate if enabled
	if cfg.validate && defaultValidator != nil {
		return defaultValidator.Struct(dst)
	}

	return nil
}

func bindFields(rv reflect.Value, meta *typeMeta, sources []Source, cfg *config, prefix string) error {
	var errs BindErrors

	for i := range meta.fields {
		fi := &meta.fields[i]

		// Handle nested struct
		if fi.IsNested {
			fv := rv.FieldByIndex(fi.Index)
			if fi.IsPtr {
				if fv.IsNil() {
					fv.Set(reflect.New(fv.Type().Elem()))
				}
				fv = fv.Elem()
			}

			nestedPrefix := prefix + fi.Key
			if nestedPrefix != "" && !strings.HasSuffix(nestedPrefix, "_") {
				nestedPrefix += "_"
			}

			nestedMeta := getMeta(fv.Type(), cfg.tagName, cfg.nestPrefix)
			if err := bindFields(fv, nestedMeta, sources, cfg, nestedPrefix); err != nil {
				if cfg.allErrors {
					if be, ok := err.(BindErrors); ok {
						errs = append(errs, be...)
					} else {
						errs = append(errs, BindError{Field: fi.Name, Key: fi.Key, Err: err})
					}
					continue
				}
				return err
			}
			continue
		}

		// Build full key with prefix
		fullKey := prefix + fi.Key

		// Look up value from sources
		var (
			raw      string
			rawSlice []string
			found    bool
		)

		// Build keys to try: primary + aliases (all with prefix applied)
		keys := []string{fullKey}
		for _, alias := range fi.Aliases {
			keys = append(keys, prefix+alias)
		}

		if fi.IsSlice {
			for _, src := range sources {
				if src == nil {
					continue
				}
				for _, k := range keys {
					if ms, ok := src.(MultiSource); ok {
						if vals := ms.GetAll(k); len(vals) > 0 {
							rawSlice = vals
							found = true
						}
					} else if v, ok := src.Get(k); ok && v != "" {
						rawSlice = strings.Split(v, ",")
						found = true
					}
					if found {
						break
					}
				}
			}
		} else {
			for _, src := range sources {
				if src == nil {
					continue
				}
				for _, k := range keys {
					if v, ok := src.Get(k); ok && v != "" {
						raw = v
						found = true
					}
					if found {
						break
					}
				}
			}
		}

		// Apply default if not found
		if !found || (raw == "" && len(rawSlice) == 0) {
			if fi.Default != "" {
				if fi.IsSlice {
					rawSlice = strings.Split(fi.Default, ",")
				} else {
					raw = fi.Default
				}
				found = true
			}
		}

		// Check required
		if fi.Required && !found {
			err := BindError{
				Field: fi.Name,
				Key:   fullKey,
				Err:   fmt.Errorf("required field is missing"),
			}
			if cfg.allErrors {
				errs = append(errs, err)
				continue
			}
			return fmt.Errorf("bindx: %w", err)
		}

		// Check omitempty: if source is empty, skip
		if fi.OmitEmpty && !found {
			continue
		}

		if !found || (raw == "" && len(rawSlice) == 0) {
			continue
		}

		fv := rv.FieldByIndex(fi.Index)
		if !fv.CanSet() {
			continue
		}

		// Handle pointer fields
		if fi.IsPtr {
			if fv.IsNil() {
				fv.Set(reflect.New(fv.Type().Elem()))
			}
			fv = fv.Elem()
		}

		var bindErr error

		if fi.IsSlice {
			bindErr = cfg.decoder.DecodeMany(*fi, rawSlice, fv)
		} else {
			// Fast path for simple strings
			if meta.allString && fi.Kind == KindString {
				fv.SetString(raw)
				if cfg.hook != nil {
					cfg.hook(fi.Name, fullKey, raw, fi.Sensitive)
				}
				continue
			}
			bindErr = cfg.decoder.Decode(*fi, raw, fv)
		}

		if bindErr != nil {
			err := BindError{
				Field: fi.Name,
				Key:   fullKey,
				Err:   bindErr,
			}
			if cfg.allErrors {
				errs = append(errs, err)
				continue
			}
			return fmt.Errorf("bindx: %w", err)
		}

		// Call hook
		if cfg.hook != nil {
			var val any
			if fi.IsSlice {
				val = rawSlice
			} else {
				val = raw
			}
			cfg.hook(fi.Name, fullKey, val, fi.Sensitive)
		}
	}

	if len(errs) > 0 {
		return errs
	}

	return nil
}

/* ==========================
   Validation
   ========================== */

// Validator is the interface for struct validation.
// Compatible with github.com/go-playground/validator/v10.
type Validator interface {
	Struct(s any) error
}

var defaultValidator Validator

// SetValidator sets the validator instance.
// Example with go-playground/validator:
//
//	import "github.com/go-playground/validator/v10"
//	bindx.SetValidator(validator.New())
func SetValidator(v Validator) {
	defaultValidator = v
}

// Validate validates a struct using the configured validator.
// Returns nil if no validator is set.
func Validate(v any) error {
	if defaultValidator == nil {
		return nil
	}
	return defaultValidator.Struct(v)
}

/* ==========================
   Metadata Cache
   ========================== */

// FieldKind represents the canonical type of a field.
type FieldKind uint8

const (
	KindString FieldKind = iota + 1
	KindInt
	KindUint
	KindBool
	KindFloat
	KindDuration
	KindTime
	KindText // implements encoding.TextUnmarshaler
)

// FieldInfo holds metadata about a single bindable field.
type FieldInfo struct {
	Index     []int        // path to field inside the struct
	Kind      FieldKind    // canonical type
	Key       string       // primary key used in Source
	Name      string       // field name for error messages
	Default   string       // default value if not found
	Aliases   []string     // alternative keys to try
	IsPtr     bool         // whether original field is a pointer
	IsSlice   bool         // whether field is a slice
	IsNested  bool         // whether this is a nested struct with prefix
	Required  bool         // whether field is required
	Sensitive bool         // whether to mask in logs
	OmitEmpty bool         // don't override if source is empty
	ElemType  reflect.Type // element type for slices
	Format    string       // time format layout (default: RFC3339)
}

// MaskValue returns a masked version of the value for logging.
func (f *FieldInfo) MaskValue(v string) string {
	if !f.Sensitive || v == "" {
		return v
	}
	if len(v) <= 4 {
		return "****"
	}
	return v[:2] + strings.Repeat("*", len(v)-4) + v[len(v)-2:]
}

type typeMeta struct {
	t         reflect.Type
	fields    []FieldInfo
	allString bool
}

type cacheKey struct {
	t          reflect.Type
	tagName    string
	nestPrefix bool
}

var metaCache sync.Map

func getMeta(t reflect.Type, tagName string, nestPrefix bool) *typeMeta {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	key := cacheKey{t: t, tagName: tagName, nestPrefix: nestPrefix}
	if m, ok := metaCache.Load(key); ok {
		return m.(*typeMeta)
	}

	m := buildMeta(t, tagName, nestPrefix)
	metaCache.Store(key, m)
	return m
}

func buildMeta(t reflect.Type, tagName string, nestPrefix bool) *typeMeta {
	m := &typeMeta{
		t:         t,
		allString: true,
	}

	numField := t.NumField()
	for i := 0; i < numField; i++ {
		f := t.Field(i)

		// Skip unexported fields
		if f.PkgPath != "" {
			continue
		}

		tag := f.Tag.Get(tagName)

		// Handle embedded anonymous struct without tag: flatten
		if f.Anonymous && f.Type.Kind() == reflect.Struct && tag == "" {
			sub := buildMeta(f.Type, tagName, nestPrefix)
			for _, sf := range sub.fields {
				sf.Index = append(append([]int{}, f.Index...), sf.Index...)
				m.fields = append(m.fields, sf)
			}
			if !sub.allString {
				m.allString = false
			}
			continue
		}

		if tag == "" || tag == "-" {
			continue
		}

		fi := parseTag(tag, f, nestPrefix)
		if fi.Kind != KindString || fi.IsSlice {
			m.allString = false
		}

		m.fields = append(m.fields, fi)
	}

	return m
}

func parseTag(tag string, f reflect.StructField, nestPrefix bool) FieldInfo {
	fi := FieldInfo{
		Index:  f.Index,
		Name:   f.Name,
		Format: time.RFC3339,
	}

	// Parse: "KEY|alias1|alias2,opt1,opt2=val,..."
	parts := strings.Split(tag, ",")

	// First part: key and aliases separated by |
	keyParts := strings.Split(parts[0], "|")
	fi.Key = strings.TrimSpace(keyParts[0])
	for _, alias := range keyParts[1:] {
		if a := strings.TrimSpace(alias); a != "" {
			fi.Aliases = append(fi.Aliases, a)
		}
	}

	// Rest: options
	var inDefault bool
	for i, opt := range parts[1:] {
		opt = strings.TrimSpace(opt)
		if inDefault {
			fi.Default += "," + opt
			continue
		}

		switch {
		case opt == "required":
			fi.Required = true
		case opt == "sensitive":
			fi.Sensitive = true
		case opt == "omitempty":
			fi.OmitEmpty = true
		case strings.HasPrefix(opt, "default="):
			fi.Default = strings.TrimPrefix(opt, "default=")
			inDefault = true
			for _, remaining := range parts[i+2:] {
				remaining = strings.TrimSpace(remaining)
				if isOption(remaining) {
					inDefault = false
					break
				}
			}
		case strings.HasPrefix(opt, "format="):
			fi.Format = strings.TrimPrefix(opt, "format=")
		}
	}

	// Determine field type
	isPtr := f.Type.Kind() == reflect.Pointer
	elemType := f.Type
	if isPtr {
		elemType = f.Type.Elem()
	}
	fi.IsPtr = isPtr

	isSlice := elemType.Kind() == reflect.Slice
	sliceElemType := elemType
	if isSlice {
		sliceElemType = elemType.Elem()
	}
	fi.IsSlice = isSlice
	fi.ElemType = sliceElemType

	// Check for nested struct with nestPrefix enabled
	if nestPrefix && !isSlice {
		checkType := elemType
		if checkType.Kind() == reflect.Pointer {
			checkType = checkType.Elem()
		}
		if checkType.Kind() == reflect.Struct && !isSpecialType(checkType) {
			fi.IsNested = true
			fi.Kind = KindString // placeholder
			return fi
		}
	}

	fi.Kind = mapKind(sliceElemType)

	return fi
}

func isOption(s string) bool {
	opts := []string{"required", "sensitive", "omitempty", "default=", "format="}
	for _, opt := range opts {
		if s == opt || strings.HasPrefix(s, opt) {
			return true
		}
	}
	return false
}

func isSpecialType(t reflect.Type) bool {
	// Types that should be decoded, not treated as nested structs
	switch t {
	case reflect.TypeOf(time.Time{}):
		return true
	}
	// Check for TextUnmarshaler
	if reflect.PtrTo(t).Implements(reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()) {
		return true
	}
	return false
}

func mapKind(t reflect.Type) FieldKind {
	// Check for special types first
	switch t {
	case reflect.TypeOf(time.Duration(0)):
		return KindDuration
	case reflect.TypeOf(time.Time{}):
		return KindTime
	}

	// Check for TextUnmarshaler
	if reflect.PtrTo(t).Implements(reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()) {
		return KindText
	}

	switch t.Kind() {
	case reflect.String:
		return KindString
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return KindInt
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return KindUint
	case reflect.Bool:
		return KindBool
	case reflect.Float32, reflect.Float64:
		return KindFloat
	default:
		return KindString
	}
}

/* ==========================
   Case Insensitive Wrapper
   ========================== */

type caseInsensitiveSource struct {
	src Source
}

func (s *caseInsensitiveSource) Get(key string) (string, bool) {
	if v, ok := s.src.Get(key); ok {
		return v, ok
	}
	if v, ok := s.src.Get(strings.ToUpper(key)); ok {
		return v, ok
	}
	return s.src.Get(strings.ToLower(key))
}

func (s *caseInsensitiveSource) GetAll(key string) []string {
	if ms, ok := s.src.(MultiSource); ok {
		if vals := ms.GetAll(key); len(vals) > 0 {
			return vals
		}
		if vals := ms.GetAll(strings.ToUpper(key)); len(vals) > 0 {
			return vals
		}
		return ms.GetAll(strings.ToLower(key))
	}
	return nil
}

/* ==========================
   Decoder
   ========================== */

// Decoder converts raw strings into Go values.
type Decoder interface {
	Decode(field FieldInfo, raw string, dst reflect.Value) error
	DecodeMany(field FieldInfo, raw []string, dst reflect.Value) error
}

type defaultDecoder struct{}

func (d *defaultDecoder) Decode(field FieldInfo, raw string, dst reflect.Value) error {
	switch field.Kind {
	case KindString:
		dst.SetString(raw)
		return nil

	case KindInt:
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return err
		}
		dst.SetInt(n)
		return nil

	case KindUint:
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return err
		}
		dst.SetUint(n)
		return nil

	case KindBool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return err
		}
		dst.SetBool(b)
		return nil

	case KindFloat:
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return err
		}
		dst.SetFloat(f)
		return nil

	case KindDuration:
		dur, err := time.ParseDuration(raw)
		if err != nil {
			return err
		}
		dst.SetInt(int64(dur))
		return nil

	case KindTime:
		t, err := time.Parse(field.Format, raw)
		if err != nil {
			return err
		}
		dst.Set(reflect.ValueOf(t))
		return nil

	case KindText:
		// Get pointer to dst for UnmarshalText
		ptr := dst.Addr().Interface().(encoding.TextUnmarshaler)
		return ptr.UnmarshalText([]byte(raw))

	default:
		dst.SetString(raw)
		return nil
	}
}

func (d *defaultDecoder) DecodeMany(field FieldInfo, raw []string, dst reflect.Value) error {
	sliceType := dst.Type()
	slice := reflect.MakeSlice(sliceType, len(raw), len(raw))

	elemField := field
	elemField.IsSlice = false

	for i, v := range raw {
		v = strings.TrimSpace(v)
		elem := slice.Index(i)

		if err := d.Decode(elemField, v, elem); err != nil {
			return fmt.Errorf("index %d: %w", i, err)
		}
	}

	dst.Set(slice)
	return nil
}

/* ==========================
   Built-in Sources
   ========================== */

// FromMap wraps map[string]string as a Source.
type mapSource struct {
	m map[string]string
}

func (s mapSource) Get(key string) (string, bool) {
	v, ok := s.m[key]
	return v, ok
}

func (mapSource) bindArg() {}

// FromMap creates a Source from a map[string]string.
func FromMap(m map[string]string) Arg {
	return mapSource{m: m}
}

// FromValues wraps url.Values as a MultiSource.
type valuesSource struct {
	v url.Values
}

func (s valuesSource) Get(key string) (string, bool) {
	if vals, ok := s.v[key]; ok && len(vals) > 0 {
		return vals[0], true
	}
	return "", false
}

func (s valuesSource) GetAll(key string) []string {
	if vals, ok := s.v[key]; ok && len(vals) > 0 {
		return vals
	}
	return nil
}

func (valuesSource) bindArg() {}

// FromValues creates a MultiSource from url.Values.
func FromValues(v url.Values) Arg {
	return valuesSource{v: v}
}

// FromEnv wraps environment variables with an optional prefix.
type envSource struct {
	prefix string
}

func (s envSource) Get(key string) (string, bool) {
	return os.LookupEnv(s.prefix + key)
}

func (envSource) bindArg() {}

// FromEnv creates a Source from environment variables.
// Final key is prefix + tag key, e.g. prefix="APP_" + tag "PORT" → env "APP_PORT".
func FromEnv(prefix string) Arg {
	return envSource{prefix: prefix}
}

// FromMapSlice wraps map[string][]string as a MultiSource.
type mapSliceSource struct {
	m map[string][]string
}

func (s mapSliceSource) Get(key string) (string, bool) {
	if vals, ok := s.m[key]; ok && len(vals) > 0 {
		return vals[0], true
	}
	return "", false
}

func (s mapSliceSource) GetAll(key string) []string {
	if vals, ok := s.m[key]; ok && len(vals) > 0 {
		return vals
	}
	return nil
}

func (mapSliceSource) bindArg() {}

// FromMapSlice creates a MultiSource from map[string][]string.
func FromMapSlice(m map[string][]string) Arg {
	return mapSliceSource{m: m}
}

// FromJSON creates a Source from JSON bytes by flattening to dot notation.
// E.g., {"db": {"host": "localhost"}} → "db.host" = "localhost"
type jsonSource struct {
	m map[string]string
}

func (s jsonSource) Get(key string) (string, bool) {
	v, ok := s.m[key]
	return v, ok
}

func (jsonSource) bindArg() {}

// FromJSON creates a Source from JSON bytes.
func FromJSON(data []byte) (Arg, error) {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}

	m := make(map[string]string)
	flattenJSON("", raw, m)
	return jsonSource{m: m}, nil
}

// FromJSONFile creates a Source from a JSON file.
func FromJSONFile(path string) (Arg, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return FromJSON(data)
}

func flattenJSON(prefix string, data map[string]any, result map[string]string) {
	for k, v := range data {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}

		switch val := v.(type) {
		case map[string]any:
			flattenJSON(key, val, result)
		case []any:
			// Convert array to comma-separated string
			parts := make([]string, len(val))
			for i, item := range val {
				parts[i] = fmt.Sprint(item)
			}
			result[key] = strings.Join(parts, ",")
		default:
			result[key] = fmt.Sprint(val)
		}
	}
}

/* ==========================
   Watch & Reload
   ========================== */

// Watcher watches for changes and triggers rebind.
type Watcher struct {
	dst      any
	args     []Arg
	interval time.Duration
	onChange func(error)
	cancel   context.CancelFunc
	mu       sync.Mutex
}

// Watch creates a new watcher that periodically rebinds dst.
func Watch(dst any, interval time.Duration, onChange func(error), args ...Arg) *Watcher {
	return &Watcher{
		dst:      dst,
		args:     args,
		interval: interval,
		onChange: onChange,
	}
}

// Start begins watching in a goroutine.
func (w *Watcher) Start(ctx context.Context) {
	w.mu.Lock()
	defer w.mu.Unlock()

	ctx, w.cancel = context.WithCancel(ctx)

	go func() {
		ticker := time.NewTicker(w.interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				err := bindAny(w.dst, w.args)
				if w.onChange != nil {
					w.onChange(err)
				}
			}
		}
	}()
}

// Stop stops the watcher.
func (w *Watcher) Stop() {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.cancel != nil {
		w.cancel()
		w.cancel = nil
	}
}

/* ==========================
   Struct Generator
   ========================== */

// GenerateStruct generates Go struct code from environment variables.
// Useful for bootstrapping config structs.
func GenerateStruct(name string, prefix string) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("type %s struct {\n", name))

	envs := os.Environ()
	for _, env := range envs {
		parts := strings.SplitN(env, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := parts[0]
		val := parts[1]

		if prefix != "" && !strings.HasPrefix(key, prefix) {
			continue
		}

		// Remove prefix for field name
		fieldKey := key
		if prefix != "" {
			fieldKey = strings.TrimPrefix(key, prefix)
		}

		// Convert to Go field name (SOME_VAR → SomeVar)
		fieldName := toGoName(fieldKey)

		// Infer type from value
		fieldType := inferType(val)

		// Tag without prefix
		tagKey := fieldKey

		sb.WriteString(fmt.Sprintf("\t%s %s `bind:\"%s\"`\n", fieldName, fieldType, tagKey))
	}

	sb.WriteString("}\n")
	return sb.String()
}

func toGoName(s string) string {
	parts := strings.Split(strings.ToLower(s), "_")
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, "")
}

func inferType(val string) string {
	// Try bool
	if val == "true" || val == "false" {
		return "bool"
	}

	// Try int
	if _, err := strconv.ParseInt(val, 10, 64); err == nil {
		return "int"
	}

	// Try float
	if _, err := strconv.ParseFloat(val, 64); err == nil {
		return "float64"
	}

	// Try duration
	if _, err := time.ParseDuration(val); err == nil {
		return "time.Duration"
	}

	// Default to string
	return "string"
}
