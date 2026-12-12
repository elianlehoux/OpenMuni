-- Lado del municipio (pasada 3): usuarios con roles por área, sesiones del
-- panel y del asistente, tokens de servicio para integraciones, auditoría
-- de solo agregar encadenada por hash, notas internas separadas de lo que
-- ve el vecino, bandeja con prioridad y responsable, y bajas de avisos.

-- ---- Usuarios y roles ----

-- email se guarda en minúsculas. clave_hash: pbkdf2-sha256$iteraciones$sal$huella.
CREATE TABLE usuarios (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  email TEXT NOT NULL UNIQUE,
  nombre TEXT NOT NULL,
  clave_hash TEXT NOT NULL,
  cuadrilla_id TEXT REFERENCES cuadrillas(id),
  activo INTEGER NOT NULL DEFAULT 1,
  debe_cambiar_clave INTEGER NOT NULL DEFAULT 0,
  intentos_fallidos INTEGER NOT NULL DEFAULT 0,
  bloqueado_hasta TEXT,
  ultimo_ingreso TEXT,
  creado TEXT NOT NULL,
  actualizado TEXT NOT NULL);

-- rol: administrador, jefe_area, operador, cuadrilla o consulta. area '*'
-- vale para todas las áreas (administrador, intendente).
CREATE TABLE usuario_areas (
  usuario_id INTEGER NOT NULL REFERENCES usuarios(id),
  area TEXT NOT NULL,
  rol TEXT NOT NULL,
  PRIMARY KEY (usuario_id, area));

-- tipo: panel (cookie HttpOnly) o asistente (Bearer para /mcp/gestion). Solo
-- se guarda la huella SHA-256 del token: con una copia de la base no se puede
-- entrar.
CREATE TABLE sesiones (
  huella TEXT PRIMARY KEY,
  usuario_id INTEGER NOT NULL REFERENCES usuarios(id),
  tipo TEXT NOT NULL,
  nombre TEXT NOT NULL DEFAULT '',
  creada TEXT NOT NULL,
  ultimo_uso TEXT NOT NULL,
  vence TEXT NOT NULL,
  ip TEXT NOT NULL DEFAULT '',
  cerrada TEXT);
CREATE INDEX sesiones_usuario ON sesiones(usuario_id, tipo);

-- Integraciones máquina a máquina: permisos y áreas acotados (JSON).
CREATE TABLE tokens_servicio (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  nombre TEXT NOT NULL UNIQUE,
  huella TEXT NOT NULL UNIQUE,
  permisos TEXT NOT NULL DEFAULT '[]',
  areas TEXT NOT NULL DEFAULT '["*"]',
  creado TEXT NOT NULL,
  creado_por INTEGER REFERENCES usuarios(id),
  vence TEXT,
  revocado TEXT,
  ultimo_uso TEXT);

-- ---- Auditoría ----

-- Cada fila encadena la huella de la anterior: borrar o cambiar una fila
-- rompe la cadena y VerificarAuditoria lo detecta. Los triggers impiden
-- UPDATE y DELETE desde la aplicación. Los datos del vecino van enmascarados.
CREATE TABLE auditoria (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  fecha TEXT NOT NULL,
  actor_tipo TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  actor_nombre TEXT NOT NULL,
  canal TEXT NOT NULL,
  accion TEXT NOT NULL,
  entidad TEXT NOT NULL,
  entidad_id TEXT NOT NULL,
  area TEXT NOT NULL DEFAULT '',
  antes TEXT NOT NULL DEFAULT '',
  despues TEXT NOT NULL DEFAULT '',
  ip TEXT NOT NULL DEFAULT '',
  hash_anterior TEXT NOT NULL,
  hash TEXT NOT NULL UNIQUE);
CREATE INDEX auditoria_entidad ON auditoria(entidad, entidad_id);
CREATE INDEX auditoria_fecha ON auditoria(fecha);
CREATE TRIGGER auditoria_sin_cambios BEFORE UPDATE ON auditoria
BEGIN SELECT RAISE(ABORT, 'la auditoría es de solo agregar'); END;
CREATE TRIGGER auditoria_sin_borrado BEFORE DELETE ON auditoria
BEGIN SELECT RAISE(ABORT, 'la auditoría es de solo agregar'); END;

-- ---- Notas internas (el vecino nunca las ve) ----

-- entidad: reclamo o expediente.
CREATE TABLE notas_internas (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  entidad TEXT NOT NULL,
  numero TEXT NOT NULL,
  usuario_id INTEGER REFERENCES usuarios(id),
  autor TEXT NOT NULL,
  texto TEXT NOT NULL,
  creada TEXT NOT NULL);
CREATE INDEX notas_internas_numero ON notas_internas(entidad, numero);

-- ---- Bandeja: prioridad, responsable y canal ----

-- prioridad: baja, normal, alta o urgente.
ALTER TABLE reclamos ADD COLUMN prioridad TEXT NOT NULL DEFAULT 'normal';
ALTER TABLE reclamos ADD COLUMN responsable_id INTEGER REFERENCES usuarios(id);
ALTER TABLE reclamos ADD COLUMN cargado_por INTEGER REFERENCES usuarios(id);
ALTER TABLE expedientes ADD COLUMN prioridad TEXT NOT NULL DEFAULT 'normal';
ALTER TABLE expedientes ADD COLUMN responsable_id INTEGER REFERENCES usuarios(id);
ALTER TABLE expedientes ADD COLUMN canal TEXT NOT NULL DEFAULT '';
ALTER TABLE expedientes ADD COLUMN cargado_por INTEGER REFERENCES usuarios(id);
CREATE INDEX reclamos_area_vence ON reclamos(area, estado, fecha_estimada);
CREATE INDEX expedientes_area_estado ON expedientes(area_actual, estado);

-- Cierre de órdenes desde la calle: foto (URL https) y quién la cerró.
ALTER TABLE ordenes_trabajo ADD COLUMN foto TEXT NOT NULL DEFAULT '';
ALTER TABLE ordenes_trabajo ADD COLUMN cerrada_por INTEGER REFERENCES usuarios(id);
CREATE INDEX ordenes_cuadrilla ON ordenes_trabajo(cuadrilla_id, estado);

-- ---- Avisos al vecino: bajas por enlace ----

-- Huella del destino (email o teléfono) que pidió no recibir más avisos.
CREATE TABLE bajas_avisos (huella TEXT PRIMARY KEY, creada TEXT NOT NULL);

