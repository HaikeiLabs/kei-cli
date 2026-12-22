package app

import (
	"encoding/json"
	"reflect"
	"strings"
	"time"
)

var hostileTime = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

// hostileFixture marshals a value of v's type with every string field set to
// hostile, so a fixture always matches what the command decodes: times are
// valid, numbers are 1, every slice and map has one entry.
func hostileFixture(v any) []byte {
	payload, err := json.Marshal(hostileValue(reflect.TypeOf(v), 0).Interface())
	if err != nil {
		panic(err)
	}
	return payload
}

func hostileValue(t reflect.Type, depth int) reflect.Value {
	v := reflect.New(t).Elem()
	if depth > 8 {
		return v
	}
	switch {
	case t == reflect.TypeOf(time.Time{}):
		v.Set(reflect.ValueOf(hostileTime))
		return v
	case t == reflect.TypeOf(json.RawMessage{}):
		raw, _ := json.Marshal(map[string]string{"value": hostile})
		v.SetBytes(raw)
		return v
	}
	switch t.Kind() {
	case reflect.String:
		v.SetString(hostile)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	case reflect.Pointer:
		v.Set(reflect.New(t.Elem()))
		v.Elem().Set(hostileValue(t.Elem(), depth+1))
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			field := t.Field(i)
			tag := field.Tag.Get("json")
			if !field.IsExported() || tag == "-" {
				continue
			}
			// An empty page token ends paging after one page.
			if strings.Contains(strings.ToLower(tag), "page_token") || strings.HasPrefix(tag, "nextPageToken") {
				continue
			}
			v.Field(i).Set(hostileValue(field.Type, depth+1))
		}
	case reflect.Slice:
		slice := reflect.MakeSlice(t, 1, 1)
		slice.Index(0).Set(hostileValue(t.Elem(), depth+1))
		v.Set(slice)
	case reflect.Map:
		m := reflect.MakeMap(t)
		key := reflect.New(t.Key()).Elem()
		if t.Key().Kind() == reflect.String {
			key.SetString(hostile)
		}
		m.SetMapIndex(key, hostileValue(t.Elem(), depth+1))
		v.Set(m)
	case reflect.Interface:
		v.Set(reflect.ValueOf(hostile))
	}
	return v
}

// withField sets key to value in a JSON object, or in every object of a JSON
// array, so a fixture can carry the ID a command looks up.
func withField(payload []byte, key string, value any) []byte {
	var one map[string]any
	if json.Unmarshal(payload, &one) == nil {
		one[key] = value
		out, _ := json.Marshal(one)
		return out
	}
	var many []map[string]any
	if err := json.Unmarshal(payload, &many); err != nil {
		panic(err)
	}
	for _, item := range many {
		item[key] = value
	}
	out, _ := json.Marshal(many)
	return out
}
