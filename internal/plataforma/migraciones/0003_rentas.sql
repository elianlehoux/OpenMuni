-- Rentas (tasas, cuotas, boletas, pagos y libre deuda), juzgado de faltas y
-- habilitaciones comerciales. Los montos van en centavos (enteros, sin
-- redondeos de punto flotante) y las fechas como AAAA-MM-DD en la hora del
-- organismo; las marcas de tiempo, en RFC 3339.

-- Configuración de cada módulo (JSON), cargada desde la semilla.
CREATE TABLE config_modulos (modulo TEXT PRIMARY KEY, valor TEXT NOT NULL);

-- Secretos generados por la plataforma (por ejemplo, la clave que firma los
-- certificados de libre deuda si no se configura una por entorno).
CREATE TABLE secretos (nombre TEXT PRIMARY KEY, valor BLOB NOT NULL);

-- ---- Rentas ----

CREATE TABLE tasas (
  id TEXT PRIMARY KEY, nombre TEXT NOT NULL, objeto TEXT NOT NULL,
  interes_diario REAL NOT NULL DEFAULT 0, recargo_segundo REAL NOT NULL DEFAULT 0,
  norma TEXT NOT NULL DEFAULT '');

CREATE TABLE objetos_imponibles (
  tipo TEXT NOT NULL, clave TEXT NOT NULL, descripcion TEXT NOT NULL DEFAULT '',
  titular TEXT NOT NULL DEFAULT '', dni TEXT NOT NULL DEFAULT '', cuit TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (tipo, clave));

-- estado: pendiente, pagada, en_plan, en_apremio, exenta. "Vencida" no se
-- guarda: se calcula con la fecha.
CREATE TABLE cuotas (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tasa_id TEXT NOT NULL REFERENCES tasas(id),
  tipo TEXT NOT NULL, clave TEXT NOT NULL, periodo TEXT NOT NULL,
  vence1 TEXT NOT NULL, monto1 INTEGER NOT NULL, vence2 TEXT, monto2 INTEGER,
  estado TEXT NOT NULL DEFAULT 'pendiente', pagada TEXT, boleta TEXT,
  UNIQUE (tasa_id, tipo, clave, periodo),
  FOREIGN KEY (tipo, clave) REFERENCES objetos_imponibles(tipo, clave));
CREATE INDEX cuotas_objeto ON cuotas(tipo, clave, estado);
CREATE INDEX cuotas_tasa ON cuotas(tasa_id, estado);

CREATE TABLE planes_pago (
  id TEXT PRIMARY KEY, nombre TEXT NOT NULL, cuotas TEXT NOT NULL DEFAULT '[]',
  interes_mensual REAL NOT NULL DEFAULT 0, anticipo REAL NOT NULL DEFAULT 0,
  cuota_minima INTEGER NOT NULL DEFAULT 0, requisitos TEXT NOT NULL DEFAULT '[]');

-- concepto: tasa o multa. estado: pendiente, pagada, reemplazada.
CREATE TABLE boletas (
  numero TEXT PRIMARY KEY, secuencia INTEGER NOT NULL UNIQUE, concepto TEXT NOT NULL,
  tipo TEXT NOT NULL DEFAULT '', clave TEXT NOT NULL DEFAULT '', items TEXT NOT NULL DEFAULT '[]',
  total INTEGER NOT NULL, valida_hasta TEXT NOT NULL, codigo_pago TEXT NOT NULL,
  cobro_id TEXT NOT NULL DEFAULT '', link TEXT NOT NULL DEFAULT '',
  estado TEXT NOT NULL DEFAULT 'pendiente', emitida TEXT NOT NULL, pagada TEXT);
CREATE INDEX boletas_cobro ON boletas(cobro_id);
CREATE TABLE boleta_cuotas (
  boleta TEXT NOT NULL REFERENCES boletas(numero), cuota_id INTEGER NOT NULL REFERENCES cuotas(id),
  importe INTEGER NOT NULL, PRIMARY KEY (boleta, cuota_id));
CREATE TABLE boleta_actas (
  boleta TEXT NOT NULL REFERENCES boletas(numero), acta TEXT NOT NULL,
  importe INTEGER NOT NULL, PRIMARY KEY (boleta, acta));

-- origen: manual (ventanilla, banco) o pasarela. Un mismo cobro de la
-- pasarela no se registra dos veces.
CREATE TABLE pagos (
  id INTEGER PRIMARY KEY AUTOINCREMENT, boleta TEXT NOT NULL REFERENCES boletas(numero),
  importe INTEGER NOT NULL, fecha TEXT NOT NULL, origen TEXT NOT NULL,
  referencia TEXT NOT NULL DEFAULT '', nota TEXT NOT NULL DEFAULT '', registrado TEXT NOT NULL);
CREATE UNIQUE INDEX pagos_referencia ON pagos(origen, referencia) WHERE referencia <> '';

CREATE TABLE certificados (
  numero TEXT PRIMARY KEY, tipo TEXT NOT NULL, clave TEXT NOT NULL,
  emitido TEXT NOT NULL, vence TEXT NOT NULL, anulado TEXT);

-- ---- Juzgado de faltas ----

CREATE TABLE infracciones (
  codigo TEXT PRIMARY KEY, descripcion TEXT NOT NULL, ordenanza TEXT NOT NULL, monto INTEGER NOT NULL);

-- estado: pendiente, en_juzgado, resuelta, pagada, anulada. "Con descuento"
-- se calcula: pendiente, sin descargo y antes de descuento_hasta.
CREATE TABLE actas (
  numero TEXT PRIMARY KEY, fecha TEXT NOT NULL, infraccion TEXT NOT NULL REFERENCES infracciones(codigo),
  patente TEXT NOT NULL DEFAULT '', dni TEXT NOT NULL DEFAULT '', cuit TEXT NOT NULL DEFAULT '',
  nombre TEXT NOT NULL DEFAULT '', lugar TEXT NOT NULL DEFAULT '', inspector TEXT NOT NULL DEFAULT '',
  monto INTEGER NOT NULL, descuento_hasta TEXT NOT NULL DEFAULT '', descuento_perdido INTEGER NOT NULL DEFAULT 0,
  estado TEXT NOT NULL, monto_resuelto INTEGER, resolucion TEXT NOT NULL DEFAULT '', resuelta TEXT,
  pagada TEXT, boleta TEXT, creada TEXT NOT NULL);
CREATE INDEX actas_patente ON actas(patente);
CREATE INDEX actas_dni ON actas(dni);

CREATE TABLE descargos (
  numero TEXT PRIMARY KEY, acta TEXT NOT NULL UNIQUE REFERENCES actas(numero),
  texto TEXT NOT NULL, nombre TEXT NOT NULL, dni TEXT NOT NULL DEFAULT '',
  email TEXT NOT NULL DEFAULT '', telefono TEXT NOT NULL DEFAULT '', presentado TEXT NOT NULL);

-- ---- Habilitaciones comerciales ----

CREATE TABLE rubros (
  id TEXT PRIMARY KEY, nombre TEXT NOT NULL, riesgo TEXT NOT NULL DEFAULT 'medio',
  requisitos TEXT NOT NULL DEFAULT '[]', inspecciones TEXT NOT NULL DEFAULT '[]',
  derecho INTEGER NOT NULL DEFAULT 0, vigencia_anios INTEGER NOT NULL DEFAULT 1,
  plazo TEXT NOT NULL DEFAULT '', palabras TEXT NOT NULL DEFAULT '[]');

-- etapa: solicitud, documentacion, inspeccion, pago_derecho, aprobada,
-- rechazada, renovacion. "Vencida" se calcula con vence.
CREATE TABLE habilitaciones (
  numero TEXT PRIMARY KEY, rubro_id TEXT NOT NULL REFERENCES rubros(id),
  cuit TEXT NOT NULL, razon_social TEXT NOT NULL DEFAULT '', nombre_fantasia TEXT NOT NULL DEFAULT '',
  domicilio TEXT NOT NULL, solicitante TEXT NOT NULL DEFAULT '', dni TEXT NOT NULL DEFAULT '',
  email TEXT NOT NULL DEFAULT '', telefono TEXT NOT NULL DEFAULT '',
  etapa TEXT NOT NULL, expediente TEXT REFERENCES expedientes(numero),
  iniciada TEXT NOT NULL, actualizada TEXT NOT NULL, otorgada TEXT, vence TEXT, motivo TEXT NOT NULL DEFAULT '');
CREATE INDEX habilitaciones_cuit ON habilitaciones(cuit);
CREATE INDEX habilitaciones_etapa ON habilitaciones(etapa);

-- resultado: aprobada, observada, rechazada.
CREATE TABLE inspecciones (
  id INTEGER PRIMARY KEY AUTOINCREMENT, habilitacion TEXT NOT NULL REFERENCES habilitaciones(numero),
  tipo TEXT NOT NULL, resultado TEXT NOT NULL, fecha TEXT NOT NULL,
  inspector TEXT NOT NULL DEFAULT '', observaciones TEXT NOT NULL DEFAULT '');
CREATE INDEX inspecciones_habilitacion ON inspecciones(habilitacion);

CREATE TABLE movimientos_habilitacion (
  id INTEGER PRIMARY KEY AUTOINCREMENT, numero TEXT NOT NULL REFERENCES habilitaciones(numero),
  fecha TEXT NOT NULL, etapa TEXT NOT NULL, detalle TEXT NOT NULL);
CREATE INDEX movimientos_habilitacion_numero ON movimientos_habilitacion(numero);
