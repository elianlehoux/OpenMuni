-- Esquema inicial (versión 0.1 de la plataforma). Usa IF NOT EXISTS porque
-- las bases creadas antes de las migraciones ya lo tienen.
CREATE TABLE IF NOT EXISTS tramites (
  id TEXT PRIMARY KEY, nombre TEXT NOT NULL, area TEXT, descripcion TEXT,
  requisitos TEXT NOT NULL DEFAULT '[]', costo TEXT, plazo TEXT, donde TEXT,
  online INTEGER NOT NULL DEFAULT 0, servicio_turno TEXT, campos TEXT NOT NULL DEFAULT '[]',
  palabras TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS expedientes (
  numero TEXT PRIMARY KEY, tramite_id TEXT NOT NULL REFERENCES tramites(id),
  titular TEXT NOT NULL, dni TEXT NOT NULL, email TEXT, telefono TEXT,
  datos TEXT NOT NULL DEFAULT '{}', estado TEXT NOT NULL, area_actual TEXT, creado TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS movimientos_expediente (
  id INTEGER PRIMARY KEY AUTOINCREMENT, numero TEXT NOT NULL REFERENCES expedientes(numero),
  fecha TEXT NOT NULL, oficina TEXT, detalle TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS categorias_reclamo (
  id TEXT PRIMARY KEY, nombre TEXT NOT NULL, area TEXT);
CREATE TABLE IF NOT EXISTS reclamos (
  numero TEXT PRIMARY KEY, categoria_id TEXT NOT NULL REFERENCES categorias_reclamo(id),
  descripcion TEXT NOT NULL, direccion TEXT NOT NULL, lat REAL, lon REAL,
  estado TEXT NOT NULL, area TEXT, nombre TEXT, dni TEXT, email TEXT, telefono TEXT, creado TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS historial_reclamo (
  id INTEGER PRIMARY KEY AUTOINCREMENT, numero TEXT NOT NULL REFERENCES reclamos(numero),
  fecha TEXT NOT NULL, oficina TEXT, detalle TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS cuadrillas (id TEXT PRIMARY KEY, nombre TEXT NOT NULL, area TEXT);
CREATE TABLE IF NOT EXISTS ordenes_trabajo (
  id INTEGER PRIMARY KEY AUTOINCREMENT, reclamo TEXT NOT NULL REFERENCES reclamos(numero),
  cuadrilla_id TEXT NOT NULL REFERENCES cuadrillas(id), estado TEXT NOT NULL,
  notas TEXT, creada TEXT NOT NULL, cerrada TEXT);
CREATE TABLE IF NOT EXISTS servicios_turno (
  id TEXT PRIMARY KEY, nombre TEXT NOT NULL, area TEXT, direccion TEXT,
  duracion_min INTEGER NOT NULL, dias TEXT NOT NULL, hora_inicio TEXT NOT NULL,
  hora_fin TEXT NOT NULL, capacidad INTEGER NOT NULL DEFAULT 1);
CREATE TABLE IF NOT EXISTS turnos (
  codigo TEXT PRIMARY KEY, servicio_id TEXT NOT NULL REFERENCES servicios_turno(id),
  inicio TEXT NOT NULL, nombre TEXT NOT NULL, dni TEXT NOT NULL, email TEXT, telefono TEXT,
  estado TEXT NOT NULL, creado TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS turnos_servicio_inicio ON turnos(servicio_id, inicio, estado);
CREATE TABLE IF NOT EXISTS obras (
  id TEXT PRIMARY KEY, nombre TEXT NOT NULL, empresa TEXT, avance INTEGER NOT NULL DEFAULT 0,
  presupuesto REAL, inicio TEXT, fin_previsto TEXT, lat REAL, lon REAL);
CREATE TABLE IF NOT EXISTS contadores (clave TEXT PRIMARY KEY, valor INTEGER NOT NULL);
