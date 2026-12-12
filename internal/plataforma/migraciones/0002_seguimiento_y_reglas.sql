-- Claves de seguimiento (solo su huella), plazas de turno con índice único
-- (sin sobreventa aunque haya varias réplicas), feriados, idempotencia,
-- confirmaciones de un solo uso, límite de intentos y resultado de órdenes.
ALTER TABLE reclamos ADD COLUMN clave_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE reclamos ADD COLUMN actualizado TEXT;
UPDATE reclamos SET actualizado = creado;
-- La versión 0.1 guardaba 0,0 cuando no había coordenadas.
UPDATE reclamos SET lat = NULL, lon = NULL WHERE lat = 0 AND lon = 0;
ALTER TABLE expedientes ADD COLUMN clave_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE turnos ADD COLUMN clave_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE turnos ADD COLUMN plaza INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turnos ADD COLUMN cancelado TEXT;
UPDATE turnos SET plaza = (SELECT COUNT(*) FROM turnos t2
  WHERE t2.servicio_id = turnos.servicio_id AND t2.inicio = turnos.inicio
    AND t2.estado = 'reservado' AND t2.rowid < turnos.rowid)
WHERE estado = 'reservado';
CREATE UNIQUE INDEX turnos_plaza_unica ON turnos(servicio_id, inicio, plaza) WHERE estado = 'reservado';
CREATE INDEX turnos_dni ON turnos(servicio_id, dni, estado);
ALTER TABLE ordenes_trabajo ADD COLUMN resultado TEXT;
CREATE INDEX ordenes_reclamo ON ordenes_trabajo(reclamo, estado);
CREATE INDEX reclamos_estado_area ON reclamos(estado, area);
CREATE INDEX historial_reclamo_numero ON historial_reclamo(numero);
CREATE INDEX movimientos_expediente_numero ON movimientos_expediente(numero);
CREATE TABLE feriados (fecha TEXT PRIMARY KEY, nombre TEXT NOT NULL, tipo TEXT NOT NULL DEFAULT 'nacional');
CREATE TABLE idempotencia (
  operacion TEXT NOT NULL, clave TEXT NOT NULL, huella TEXT NOT NULL,
  respuesta TEXT NOT NULL, creado TEXT NOT NULL, PRIMARY KEY (operacion, clave));
CREATE TABLE confirmaciones_usadas (id TEXT PRIMARY KEY, clave_idempotencia TEXT NOT NULL DEFAULT '', vence TEXT NOT NULL);
CREATE TABLE intentos_fallidos (recurso TEXT NOT NULL, momento TEXT NOT NULL);
CREATE INDEX intentos_recurso ON intentos_fallidos(recurso, momento);
CREATE INDEX idempotencia_creado ON idempotencia(creado);
CREATE INDEX confirmaciones_vence ON confirmaciones_usadas(vence);
