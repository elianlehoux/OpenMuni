-- Servicios al vecino (pasada 2, frente B): información útil, avisos,
-- reclamos y turnos a fondo, expedientes con estados cerrados, mascotas y
-- la cola de avisos al vecino.

-- ---- Información útil ----
CREATE TABLE oficinas (
  id TEXT PRIMARY KEY, nombre TEXT NOT NULL, area TEXT NOT NULL DEFAULT '',
  direccion TEXT NOT NULL DEFAULT '', localidad TEXT NOT NULL DEFAULT '',
  horario TEXT NOT NULL DEFAULT '', telefono TEXT NOT NULL DEFAULT '', email TEXT NOT NULL DEFAULT '',
  tramites TEXT NOT NULL DEFAULT '[]', palabras TEXT NOT NULL DEFAULT '',
  accesibilidad TEXT NOT NULL DEFAULT '', lat REAL, lon REAL);
CREATE TABLE telefonos_utiles (
  id TEXT PRIMARY KEY, servicio TEXT NOT NULL, telefono TEXT NOT NULL,
  detalle TEXT NOT NULL DEFAULT '', emergencia INTEGER NOT NULL DEFAULT 0,
  area TEXT NOT NULL DEFAULT '', orden INTEGER NOT NULL DEFAULT 0);
CREATE TABLE farmacias (
  id TEXT PRIMARY KEY, nombre TEXT NOT NULL, direccion TEXT NOT NULL,
  localidad TEXT NOT NULL DEFAULT '', telefono TEXT NOT NULL DEFAULT '');
-- Un turno va de fecha+desde hasta el día siguiente a la hora hasta.
CREATE TABLE farmacias_turno (
  farmacia_id TEXT NOT NULL REFERENCES farmacias(id), fecha TEXT NOT NULL,
  desde TEXT NOT NULL DEFAULT '08:00', hasta TEXT NOT NULL DEFAULT '08:00',
  PRIMARY KEY (farmacia_id, fecha));
CREATE INDEX farmacias_turno_fecha ON farmacias_turno(fecha);
-- calles: [{"calle":"San Martín","desde":0,"hasta":999}]; barrios: ["Centro"].
CREATE TABLE zonas_recoleccion (
  id TEXT PRIMARY KEY, nombre TEXT NOT NULL, localidad TEXT NOT NULL DEFAULT '',
  barrios TEXT NOT NULL DEFAULT '[]', calles TEXT NOT NULL DEFAULT '[]');
-- en_feriado: no_pasa, pasa o dia_siguiente.
CREATE TABLE horarios_recoleccion (
  zona_id TEXT NOT NULL REFERENCES zonas_recoleccion(id), tipo TEXT NOT NULL,
  dias TEXT NOT NULL, desde TEXT NOT NULL, hasta TEXT NOT NULL,
  en_feriado TEXT NOT NULL DEFAULT 'no_pasa', PRIMARY KEY (zona_id, tipo));
CREATE TABLE avisos (
  id TEXT PRIMARY KEY, tipo TEXT NOT NULL, titulo TEXT NOT NULL, detalle TEXT NOT NULL DEFAULT '',
  zona TEXT NOT NULL DEFAULT '', desde TEXT NOT NULL, hasta TEXT NOT NULL,
  fuente TEXT NOT NULL DEFAULT '', creado TEXT NOT NULL, actualizado TEXT NOT NULL);
CREATE INDEX avisos_vigencia ON avisos(hasta, desde);

-- ---- Reclamos a fondo ----
ALTER TABLE categorias_reclamo ADD COLUMN plazo_dias INTEGER;
-- deriva_a: {"organismo":"...","contacto":"...","motivo":"..."}; el reclamo no se carga acá.
ALTER TABLE categorias_reclamo ADD COLUMN deriva_a TEXT;
ALTER TABLE reclamos ADD COLUMN fotos TEXT NOT NULL DEFAULT '[]';
ALTER TABLE reclamos ADD COLUMN canal TEXT NOT NULL DEFAULT '';
ALTER TABLE reclamos ADD COLUMN acepta_avisos INTEGER NOT NULL DEFAULT 0;
ALTER TABLE reclamos ADD COLUMN fecha_estimada TEXT;
ALTER TABLE reclamos ADD COLUMN cerrado_en TEXT;
ALTER TABLE reclamos ADD COLUMN reaperturas INTEGER NOT NULL DEFAULT 0;
ALTER TABLE reclamos ADD COLUMN calificacion INTEGER;
ALTER TABLE reclamos ADD COLUMN comentario_calificacion TEXT;
ALTER TABLE reclamos ADD COLUMN duplicado_de TEXT;
CREATE INDEX reclamos_categoria_creado ON reclamos(categoria_id, creado);
CREATE TABLE adhesiones_reclamo (
  id INTEGER PRIMARY KEY AUTOINCREMENT, numero TEXT NOT NULL REFERENCES reclamos(numero),
  nombre TEXT NOT NULL DEFAULT '', dni TEXT NOT NULL DEFAULT '', email TEXT NOT NULL DEFAULT '',
  telefono TEXT NOT NULL DEFAULT '', acepta_avisos INTEGER NOT NULL DEFAULT 0,
  canal TEXT NOT NULL DEFAULT '', creado TEXT NOT NULL);
CREATE INDEX adhesiones_numero ON adhesiones_reclamo(numero);

-- ---- Turnos a fondo ----
ALTER TABLE servicios_turno ADD COLUMN que_llevar TEXT NOT NULL DEFAULT '[]';
ALTER TABLE servicios_turno ADD COLUMN cancelar_hasta_horas INTEGER NOT NULL DEFAULT 0;
ALTER TABLE servicios_turno ADD COLUMN accesibilidad TEXT NOT NULL DEFAULT '';
ALTER TABLE servicios_turno ADD COLUMN para TEXT NOT NULL DEFAULT '["persona"]';
ALTER TABLE servicios_turno ADD COLUMN castracion INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turnos ADD COLUMN para TEXT;
ALTER TABLE turnos ADD COLUMN accesibilidad TEXT NOT NULL DEFAULT '';
ALTER TABLE turnos ADD COLUMN asistencia TEXT;
ALTER TABLE turnos ADD COLUMN acepta_avisos INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turnos ADD COLUMN mascota_id TEXT;
ALTER TABLE turnos ADD COLUMN reprogramaciones INTEGER NOT NULL DEFAULT 0;
CREATE INDEX turnos_dni_asistencia ON turnos(dni, asistencia, inicio);
CREATE TABLE bloqueos_agenda (
  id INTEGER PRIMARY KEY AUTOINCREMENT, servicio_id TEXT NOT NULL REFERENCES servicios_turno(id),
  desde TEXT NOT NULL, hasta TEXT NOT NULL, motivo TEXT NOT NULL, creado TEXT NOT NULL);
CREATE INDEX bloqueos_servicio ON bloqueos_agenda(servicio_id, desde);

-- ---- Expedientes ----
ALTER TABLE tramites ADD COLUMN plazo_dias INTEGER;
ALTER TABLE expedientes ADD COLUMN caratula TEXT NOT NULL DEFAULT '';
ALTER TABLE expedientes ADD COLUMN fecha_estimada TEXT;
ALTER TABLE expedientes ADD COLUMN acepta_avisos INTEGER NOT NULL DEFAULT 0;
UPDATE expedientes SET estado = 'en_revision' WHERE estado = 'en_curso';
CREATE TABLE pases_expediente (
  id INTEGER PRIMARY KEY AUTOINCREMENT, numero TEXT NOT NULL REFERENCES expedientes(numero),
  desde TEXT NOT NULL, hacia TEXT NOT NULL, detalle TEXT NOT NULL,
  enviado TEXT NOT NULL, recibido TEXT, recibido_por TEXT NOT NULL DEFAULT '');
CREATE INDEX pases_numero ON pases_expediente(numero);
CREATE TABLE observaciones_expediente (
  id INTEGER PRIMARY KEY AUTOINCREMENT, numero TEXT NOT NULL REFERENCES expedientes(numero),
  area TEXT NOT NULL, texto TEXT NOT NULL, creada TEXT NOT NULL,
  respuesta TEXT, adjuntos TEXT NOT NULL DEFAULT '[]', respondida TEXT);
CREATE INDEX observaciones_numero ON observaciones_expediente(numero);

-- ---- Mascotas ----
CREATE TABLE mascotas (
  id TEXT PRIMARY KEY, nombre TEXT NOT NULL, especie TEXT NOT NULL, raza TEXT NOT NULL DEFAULT '',
  sexo TEXT NOT NULL DEFAULT '', color TEXT NOT NULL DEFAULT '', castrada INTEGER NOT NULL DEFAULT 0,
  antirrabica TEXT NOT NULL DEFAULT '', chip TEXT NOT NULL DEFAULT '',
  titular TEXT NOT NULL, dni TEXT NOT NULL, email TEXT NOT NULL DEFAULT '', telefono TEXT NOT NULL DEFAULT '',
  clave_hash TEXT NOT NULL, creado TEXT NOT NULL);
CREATE UNIQUE INDEX mascotas_chip ON mascotas(chip) WHERE chip <> '';
CREATE INDEX mascotas_dni ON mascotas(dni);
-- El contacto se publica solo si mostrar_contacto = 1 (consentimiento).
CREATE TABLE reportes_mascota (
  numero TEXT PRIMARY KEY, tipo TEXT NOT NULL, mascota_id TEXT REFERENCES mascotas(id),
  especie TEXT NOT NULL, nombre TEXT NOT NULL DEFAULT '', raza TEXT NOT NULL DEFAULT '',
  color TEXT NOT NULL DEFAULT '', senas TEXT NOT NULL DEFAULT '', zona TEXT NOT NULL,
  fecha TEXT NOT NULL, foto TEXT NOT NULL DEFAULT '',
  contacto_nombre TEXT NOT NULL DEFAULT '', contacto_telefono TEXT NOT NULL DEFAULT '',
  contacto_email TEXT NOT NULL DEFAULT '', mostrar_contacto INTEGER NOT NULL DEFAULT 0,
  estado TEXT NOT NULL, clave_hash TEXT NOT NULL, creado TEXT NOT NULL);
CREATE INDEX reportes_mascota_estado ON reportes_mascota(estado, tipo, fecha);

-- ---- Cola de avisos al vecino (outbox) ----
CREATE TABLE avisos_vecino (
  id INTEGER PRIMARY KEY AUTOINCREMENT, canal TEXT NOT NULL, destino TEXT NOT NULL,
  asunto TEXT NOT NULL, cuerpo TEXT NOT NULL, referencia TEXT NOT NULL,
  creado TEXT NOT NULL, intentos INTEGER NOT NULL DEFAULT 0, proximo TEXT NOT NULL,
  enviado TEXT, error TEXT NOT NULL DEFAULT '');
CREATE INDEX avisos_vecino_pendientes ON avisos_vecino(enviado, proximo);
