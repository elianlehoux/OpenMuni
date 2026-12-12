-- Pasada 4: interoperabilidad. Pedidos que llegaron por Open311 (con el
-- token que se le devolvió a la integración) y la clave HMAC de la que se
-- derivan las claves de los calendarios de turnos. La clave se genera acá
-- con randomblob (CSPRNG de SQLite) para que exista desde el primer turno.
CREATE TABLE open311_pedidos (
  token TEXT PRIMARY KEY, numero TEXT NOT NULL REFERENCES reclamos(numero),
  integracion TEXT NOT NULL, cuenta TEXT NOT NULL DEFAULT '', creado TEXT NOT NULL);
CREATE INDEX open311_pedidos_numero ON open311_pedidos(numero);
INSERT INTO secretos(nombre, valor) VALUES('interop', randomblob(32)) ON CONFLICT(nombre) DO NOTHING;
