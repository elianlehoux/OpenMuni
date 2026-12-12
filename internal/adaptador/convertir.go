package adaptador

// Conversión de tipos: los sistemas viejos devuelven ids numéricos, "S"/"N"
// en lugar de booleanos, números como texto y fechas dd/mm/aaaa. Antes de
// volcar una respuesta en un tipo del perfil, cada valor se lleva al tipo de
// destino; así un "codigo": 123 no rompe toda una búsqueda.

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// textoDe convierte un valor simple en texto sin notación científica.
func textoDe(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1e15 {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case float32:
		return textoDe(float64(x))
	case int64:
		return strconv.FormatInt(x, 10)
	case int:
		return strconv.Itoa(x)
	case bool:
		if x {
			return "sí"
		}
		return "no"
	case []byte:
		return string(x)
	case time.Time:
		return fechaISO(x)
	}
	return fmt.Sprint(v)
}

// aBool interpreta las formas habituales de un sí/no.
func aBool(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case float64:
		return x != 0, true
	case int64:
		return x != 0, true
	case int:
		return x != 0, true
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "1", "s", "si", "sí", "y", "yes", "true", "verdadero", "v", "t", "on", "x":
			return true, true
		case "0", "n", "no", "false", "falso", "f", "off", "":
			return false, true
		}
	}
	return false, false
}

// aNumero interpreta números, también como texto con coma decimal.
func aNumero(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int64:
		return float64(x), true
	case int:
		return float64(x), true
	case string:
		t := strings.TrimSpace(x)
		if f, err := strconv.ParseFloat(t, 64); err == nil {
			return f, true
		}
		// 1.234,56 (formato local)
		if strings.Contains(t, ",") {
			t = strings.ReplaceAll(strings.ReplaceAll(t, ".", ""), ",", ".")
			if f, err := strconv.ParseFloat(t, 64); err == nil {
				return f, true
			}
		}
	}
	return 0, false
}

// formatosFecha que se ven en sistemas municipales.
var formatosFecha = []string{
	time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02",
	"02/01/2006 15:04:05", "02/01/2006 15:04", "02/01/2006", "2/1/2006 15:04", "2/1/2006",
	"02-01-2006 15:04", "02-01-2006", "02.01.2006", "20060102",
}

// aFecha lleva una fecha a ISO: "2006-01-02" o "2006-01-02T15:04" (con
// segundos solo si los hay). Las fechas con zona se dejan en RFC 3339.
func aFecha(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	for _, f := range formatosFecha {
		t, err := time.Parse(f, s)
		if err != nil {
			continue
		}
		if f == time.RFC3339 {
			return t.Format(time.RFC3339), true
		}
		if !strings.Contains(f, "15") {
			return t.Format("2006-01-02"), true
		}
		return fechaISO(t), true
	}
	return "", false
}

func fechaISO(t time.Time) string {
	if t.Second() != 0 {
		return t.Format("2006-01-02T15:04:05")
	}
	return t.Format("2006-01-02T15:04")
}

// camposFecha son campos del perfil que son fechas para mostrar. Si el
// sistema las da como dd/mm/aaaa se pasan a ISO. "inicio" (de turnos) no está:
// vuelve al sistema al reservar y tiene que quedar como él lo espera; para
// convertirlo, el conector lo marca con tipo: fecha.
var camposFecha = map[string]bool{"creado": true, "actualizado": true, "fecha": true}

// coercer lleva un valor genérico (de JSON, SQL o HTML) al tipo de destino.
// Lo que no se puede convertir queda igual y falla después, con un error claro.
func coercer(v any, t reflect.Type, campo string) any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if v == nil {
		return nil
	}
	switch t.Kind() {
	case reflect.String:
		switch x := v.(type) {
		case map[string]any, []any:
			return v
		case string:
			if camposFecha[campo] {
				if f, ok := aFecha(x); ok {
					return f
				}
			}
			return strings.TrimSpace(x)
		default:
			return textoDe(v)
		}
	case reflect.Bool:
		if b, ok := aBool(v); ok {
			return b
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if f, ok := aNumero(v); ok {
			return math.Trunc(f)
		}
	case reflect.Float32, reflect.Float64:
		if f, ok := aNumero(v); ok {
			return f
		}
	case reflect.Slice:
		el := t.Elem()
		switch x := v.(type) {
		case []any:
			out := make([]any, 0, len(x))
			for _, e := range x {
				if e == nil {
					continue
				}
				out = append(out, coercer(e, el, campo))
			}
			return out
		case string:
			if el.Kind() == reflect.String { // un texto donde va una lista: una lista de uno
				if strings.TrimSpace(x) == "" {
					return []any{}
				}
				return []any{strings.TrimSpace(x)}
			}
		}
	case reflect.Map:
		if x, ok := v.(map[string]any); ok {
			out := make(map[string]any, len(x))
			for k, e := range x {
				out[k] = coercer(e, t.Elem(), k)
			}
			return out
		}
	case reflect.Struct:
		x, ok := v.(map[string]any)
		if !ok {
			return v
		}
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = e
		}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			if f.Anonymous && f.Type.Kind() == reflect.Struct {
				if m, ok := coercer(out, f.Type, "").(map[string]any); ok {
					out = m
				}
				continue
			}
			nombre, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if nombre == "-" {
				continue
			}
			if nombre == "" {
				nombre = f.Name
			}
			for k, e := range out {
				if strings.EqualFold(k, nombre) {
					out[k] = coercer(e, f.Type, nombre)
				}
			}
		}
		return out
	}
	return v
}

// errFormaRespuesta: la respuesta, aun convertida, no encaja en el perfil.
var errFormaRespuesta = errors.New("la respuesta del sistema del municipio no se pudo interpretar")

// llenar vuelca el resultado de una operación en un tipo del perfil,
// convirtiendo cada valor al tipo de destino.
func llenar(res any, dst any) error {
	t := reflect.TypeOf(dst)
	if t == nil || t.Kind() != reflect.Pointer {
		return errors.New("llenar: destino inválido")
	}
	bs, err := json.Marshal(coercer(res, t.Elem(), ""))
	if err != nil {
		return fmt.Errorf("%w: %v", errFormaRespuesta, err)
	}
	if err := json.Unmarshal(bs, dst); err != nil {
		return fmt.Errorf("%w: %v", errFormaRespuesta, err)
	}
	return nil
}
