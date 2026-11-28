package lib

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strconv"
)

// Bind fills dst, a pointer to a struct, from the request.
//
// The JSON body is decoded first, and unknown fields are rejected. Then fields
// tagged `form:"name"` are set from query parameters, and fields tagged
// `path:"name"` are set from path values. Query and path values override
// values from the body. Malformed input returns an *HTTPError with status 400.
func Bind(r *http.Request, dst any) error {
	if r.Body != nil {
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(dst); err != nil && !errors.Is(err, io.EOF) {
			return NewHTTPError(http.StatusBadRequest, "invalid JSON body: "+err.Error())
		}
	}

	v := reflect.ValueOf(dst).Elem()
	if v.Kind() != reflect.Struct {
		return nil
	}

	query := r.URL.Query()
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		fv := v.Field(i)

		if name := field.Tag.Get("form"); name != "" {
			if vals := query[name]; len(vals) > 0 {
				if err := setField(fv, vals[0], name); err != nil {
					return err
				}
			}
		}

		if name := field.Tag.Get("path"); name != "" {
			if s := r.PathValue(name); s != "" {
				if err := setField(fv, s, name); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

// setField parses s into fv according to fv's kind. A value that does not
// parse returns an *HTTPError. An unsupported field type returns a plain error,
// which Wrap reports as a 500 because it is a bug in the request struct.
func setField(fv reflect.Value, s, name string) error {
	invalid := NewHTTPError(http.StatusBadRequest, fmt.Sprintf("invalid value for %q", name))

	switch fv.Kind() {
	case reflect.String:
		fv.SetString(s)
	case reflect.Bool:
		b, err := strconv.ParseBool(s)
		if err != nil {
			return invalid
		}
		fv.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(s, 10, fv.Type().Bits())
		if err != nil {
			return invalid
		}
		fv.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(s, 10, fv.Type().Bits())
		if err != nil {
			return invalid
		}
		fv.SetUint(n)
	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(s, fv.Type().Bits())
		if err != nil {
			return invalid
		}
		fv.SetFloat(f)
	default:
		return fmt.Errorf("unsupported field type %s for %q", fv.Type(), name)
	}

	return nil
}
