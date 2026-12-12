// Package dominio reúne las reglas que comparten todos los canales de
// OpenMuni (MCP, API REST y gestión): errores tipados, validación y
// normalización de datos del vecino, códigos públicos y utilidades de texto.
// No depende de ningún otro paquete del proyecto.
package dominio

import (
	"errors"
	"net/http"
)

// Tipo clasifica un error del dominio. Cada canal lo traduce a su forma: la
// API REST a un código HTTP y el perfil MCP a un error estructurado.
type Tipo int

const (
	// Invalido: falta un dato o tiene mal formato (HTTP 400).
	Invalido Tipo = iota + 1
	// NoEncontrado: el recurso no existe o la credencial no coincide (HTTP 404).
	NoEncontrado
	// Conflicto: el estado actual impide la operación (HTTP 409).
	Conflicto
	// Regla: el dato es válido pero no cumple una regla del municipio (HTTP 422).
	Regla
	// Limite: demasiados intentos (HTTP 429).
	Limite
	// NoSoportado: el organismo no ofrece la función (HTTP 501).
	NoSoportado
	// Prohibido: quien pide no tiene permiso para esa operación o esa área
	// (HTTP 403). Lo usa la gestión interna (roles por área).
	Prohibido
)

// Errores centinela. Los backends que no usan Error pueden devolverlos (o
// envolverlos con %w) y todos los canales los reconocen.
var (
	ErrNoEncontrado = errors.New("no se encontró lo que buscás")
	ErrNoSoportado  = errors.New("esta función no está disponible en este organismo")
)

// Error es un error del dominio con lo que necesita un asistente de IA para
// seguir: qué campo falló, qué decirle al vecino y qué hacer después.
type Error struct {
	Tipo        Tipo
	Codigo      string // estable, en snake_case: "dni_invalido", "categoria_inexistente"
	Campo       string // campo de la entrada que falló, si corresponde
	Mensaje     string // en lenguaje claro, apto para el vecino
	QueHacer    string // instrucción para el modelo o la app
	Herramienta string // herramienta MCP sugerida para seguir, si hay una
}

func (e *Error) Error() string { return e.Mensaje }

// Is permite usar errors.Is(err, ErrNoEncontrado) y errors.Is(err, ErrNoSoportado).
func (e *Error) Is(target error) bool {
	switch target {
	case ErrNoEncontrado:
		return e.Tipo == NoEncontrado
	case ErrNoSoportado:
		return e.Tipo == NoSoportado
	}
	return false
}

// HTTP devuelve el código HTTP que le corresponde.
func (e *Error) HTTP() int {
	switch e.Tipo {
	case Invalido:
		return http.StatusBadRequest
	case NoEncontrado:
		return http.StatusNotFound
	case Conflicto:
		return http.StatusConflict
	case Regla:
		return http.StatusUnprocessableEntity
	case Limite:
		return http.StatusTooManyRequests
	case NoSoportado:
		return http.StatusNotImplemented
	case Prohibido:
		return http.StatusForbidden
	}
	return http.StatusInternalServerError
}

// Con devuelve una copia con la herramienta sugerida.
func (e *Error) Con(herramienta string) *Error {
	c := *e
	c.Herramienta = herramienta
	return &c
}

// ErrInvalido arma un error de dato faltante o mal formado.
func ErrInvalido(codigo, campo, mensaje, queHacer string) *Error {
	return &Error{Tipo: Invalido, Codigo: codigo, Campo: campo, Mensaje: mensaje, QueHacer: queHacer}
}

// ErrRegla arma un error de regla de negocio.
func ErrRegla(codigo, campo, mensaje, queHacer string) *Error {
	return &Error{Tipo: Regla, Codigo: codigo, Campo: campo, Mensaje: mensaje, QueHacer: queHacer}
}

// ErrConflicto arma un error de estado.
func ErrConflicto(codigo, mensaje, queHacer string) *Error {
	return &Error{Tipo: Conflicto, Codigo: codigo, Mensaje: mensaje, QueHacer: queHacer}
}

// ErrFaltante arma un error de recurso inexistente.
func ErrFaltante(codigo, mensaje, queHacer string) *Error {
	return &Error{Tipo: NoEncontrado, Codigo: codigo, Mensaje: mensaje, QueHacer: queHacer}
}

// ErrProhibido arma un error de permisos.
func ErrProhibido(codigo, mensaje, queHacer string) *Error {
	return &Error{Tipo: Prohibido, Codigo: codigo, Mensaje: mensaje, QueHacer: queHacer}
}

// ErrLimite arma un error por demasiados intentos.
func ErrLimite(mensaje, queHacer string) *Error {
	return &Error{Tipo: Limite, Codigo: "demasiados_intentos", Mensaje: mensaje, QueHacer: queHacer}
}

// Como extrae el error del dominio. Reconoce también los centinelas; para
// cualquier otro error devuelve nil (es un error interno).
func Como(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	switch {
	case errors.Is(err, ErrNoEncontrado):
		return &Error{Tipo: NoEncontrado, Codigo: "no_encontrado", Mensaje: err.Error()}
	case errors.Is(err, ErrNoSoportado):
		return &Error{Tipo: NoSoportado, Codigo: "no_soportado", Mensaje: err.Error(),
			QueHacer: "Este organismo no ofrece esta función por este canal. Dale al vecino el contacto que devuelve info_municipio."}
	}
	return nil
}
