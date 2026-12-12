package plataforma

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"openmuni/internal/dominio"
	"openmuni/internal/perfil"
)

// Pruebas de la gestión interna: permisos por área y rol, sesiones que
// vencen, auditoría encadenada (y su manipulación), tablero con datos
// conocidos y el panel con un navegador de mentira.

func reclamoDePrueba(t *testing.T, s *Store, cat, dir string, v perfil.Vecino) string {
	t.Helper()
	r, err := s.CrearReclamo(ctxb, perfil.NuevoReclamo{Categoria: cat, Descripcion: "Problema de prueba en la vía pública", Direccion: dir, Vecino: v})
	if err != nil {
		t.Fatal(err)
	}
	return r.Numero
}

func codigoDe(err error) string {
	if e := dominio.Como(err); e != nil {
		return e.Codigo
	}
	return ""
}

func TestGestion_PermisosPorAreaYRol(t *testing.T) {
	s := nuevaPrueba(t)
	usuarioDePrueba(t, s, "op@muni.test", "", RolArea{Area: "Obras públicas", Rol: RolOperador})
	usuarioDePrueba(t, s, "jefe@muni.test", "", RolArea{Area: "Obras públicas", Rol: RolJefeArea})
	usuarioDePrueba(t, s, "cuad@muni.test", "obras-1", RolArea{Area: "Obras públicas", Rol: RolCuadrilla})
	usuarioDePrueba(t, s, "intendente@muni.test", "", RolArea{Area: TodasLasAreas, Rol: RolConsulta})
	op, jefe, cuad, consulta := actorDePrueba(t, s, "op@muni.test"), actorDePrueba(t, s, "jefe@muni.test"),
		actorDePrueba(t, s, "cuad@muni.test"), actorDePrueba(t, s, "intendente@muni.test")

	bache := reclamoDePrueba(t, s, "bache", "San Martín 100", vecina)
	luz := reclamoDePrueba(t, s, "luminaria", "Belgrano 200", vecina)

	// El operador no ve casos de otra área, ni en la ficha ni en la bandeja.
	if _, err := s.VerReclamo(ctxb, op, luz); dominio.Como(err) == nil || dominio.Como(err).Tipo != dominio.Prohibido || codigoDe(err) != "otra_area" {
		t.Fatalf("operador de Obras viendo Alumbrado: %v", err)
	}
	if err := s.ResponderVecino(ctxb, op, CasoReclamo, luz, "hola"); codigoDe(err) != "otra_area" {
		t.Fatalf("operador de Obras respondiendo en Alumbrado: %v", err)
	}
	p, err := s.Bandeja(ctxb, op, FiltroBandeja{})
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range p.Items {
		if i.Area != "Obras públicas" {
			t.Fatalf("la bandeja del operador trae %s de %s", i.Numero, i.Area)
		}
	}
	if _, err := s.Bandeja(ctxb, op, FiltroBandeja{Area: "Alumbrado"}); codigoDe(err) != "sin_permiso" {
		t.Fatalf("filtrar por un área ajena: %v", err)
	}

	// El operador ve el contacto; consulta lo ve enmascarado y no escribe.
	f, err := s.VerReclamo(ctxb, op, bache)
	if err != nil || f.Vecino.Enmascarado || f.Vecino.DNI != vecina.DNI {
		t.Fatalf("operador: %+v %v", f.Vecino, err)
	}
	f, err = s.VerReclamo(ctxb, consulta, bache)
	if err != nil || !f.Vecino.Enmascarado || f.Vecino.DNI == vecina.DNI || strings.Contains(f.Vecino.Email, "ana@") {
		t.Fatalf("consulta tiene que ver los datos enmascarados: %+v %v", f.Vecino, err)
	}
	if _, err := s.AgregarNota(ctxb, consulta, CasoReclamo, bache, "nota"); codigoDe(err) != "sin_permiso" {
		t.Fatalf("consulta escribiendo una nota: %v", err)
	}

	// Asignar a otra persona es del jefe; el operador solo toma.
	idJefe := jefe.ID
	if err := s.AsignarCaso(ctxb, op, CasoReclamo, bache, CambioAsignacion{ResponsableID: &idJefe}); codigoDe(err) != "sin_permiso" {
		t.Fatalf("operador asignando a otro: %v", err)
	}
	idOp := op.ID
	if err := s.AsignarCaso(ctxb, op, CasoReclamo, bache, CambioAsignacion{ResponsableID: &idOp}); err != nil {
		t.Fatalf("operador tomando un caso libre: %v", err)
	}
	if err := s.AsignarCaso(ctxb, jefe, CasoReclamo, bache, CambioAsignacion{Prioridad: PrioridadUrgente}); err != nil {
		t.Fatal(err)
	}

	// La cuadrilla: sin orden no ve el reclamo; con orden lo ve recortado,
	// no puede rechazarlo y cierra solo su orden.
	if _, err := s.VerReclamo(ctxb, cuad, bache); codigoDe(err) != "otra_area" {
		t.Fatalf("cuadrilla sin orden: %v", err)
	}
	o, err := s.CrearOrdenComo(ctxb, jefe, bache, "obras-1", "Llevar asfalto")
	if err != nil {
		t.Fatal(err)
	}
	f, err = s.VerReclamo(ctxb, cuad, bache)
	if err != nil || !f.SoloCuadrilla || !f.Vecino.Enmascarado || len(f.Notas) != 0 {
		t.Fatalf("ficha de cuadrilla: %+v %v", f, err)
	}
	if _, err := s.CambiarEstadoReclamoComo(ctxb, cuad, bache, ReclamoRechazado, "no corresponde"); codigoDe(err) != "sin_permiso" {
		t.Fatalf("la cuadrilla no puede rechazar: %v", err)
	}
	if _, err := s.CambiarEstadoReclamoComo(ctxb, cuad, bache, ReclamoEnCurso, ""); codigoDe(err) != "sin_permiso" {
		t.Fatalf("la cuadrilla no cambia estados: %v", err)
	}
	o2, err := s.CrearOrdenComo(ctxb, jefe, reclamoDePrueba(t, s, "bache", "Mitre 300", perfil.Vecino{}), "obras-1", "Repaso")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CerrarOrdenComo(ctxb, cuad, o.ID, ResultadoRealizada, "Bacheado", ""); err != nil {
		t.Fatalf("la cuadrilla cierra su orden: %v", err)
	}
	// Una cuadrilla de otra área no puede cerrar órdenes de Obras.
	usuarioDePrueba(t, s, "luz@muni.test", "alumbrado-1", RolArea{Area: "Alumbrado", Rol: RolCuadrilla})
	if _, err := s.CerrarOrdenComo(ctxb, actorDePrueba(t, s, "luz@muni.test"), o2.ID, ResultadoRealizada, "", ""); err == nil {
		t.Fatal("una cuadrilla de Alumbrado cerró una orden de Obras")
	}

	// Usuarios y auditoría: solo administrador.
	if _, err := s.ListarAuditoria(ctxb, jefe, FiltroAuditoria{}); codigoDe(err) != "sin_permiso" {
		t.Fatalf("jefe leyendo la auditoría: %v", err)
	}
	if _, err := s.CrearUsuario(ctxb, jefe, NuevoUsuario{Email: "x@muni.test", Nombre: "X", Clave: claveDePrueba,
		Roles: []RolArea{{Area: "Obras públicas", Rol: RolOperador}}}); codigoDe(err) != "sin_permiso" {
		t.Fatalf("jefe creando usuarios: %v", err)
	}
}

func TestGestion_SesionesVencen(t *testing.T) {
	s := nuevaPrueba(t)
	usuarioDePrueba(t, s, "op@muni.test", "", RolArea{Area: "Obras públicas", Rol: RolOperador})
	t0 := s.Ahora()
	reloj := func(d time.Duration) { s.FijarReloj(func() time.Time { return t0.Add(d) }) }

	// Inactividad: una hora sin uso cierra la sesión.
	tok, _, err := s.Ingresar(ctxb, "op@muni.test", claveDePrueba, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	reloj(InactividadPanel + time.Minute)
	if _, err := s.ResolverSesion(ctxb, tok, SesionPanel); err == nil {
		t.Fatal("la sesión inactiva más de una hora sigue abierta")
	}

	// Con uso sigue abierta, pero nunca más de VidaSesionPanel.
	reloj(0)
	tok, _, err = s.Ingresar(ctxb, "op@muni.test", claveDePrueba, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	for d := 50 * time.Minute; d < VidaSesionPanel; d += 50 * time.Minute {
		reloj(d)
		if _, err := s.ResolverSesion(ctxb, tok, SesionPanel); err != nil {
			t.Fatalf("la sesión en uso se cerró a los %v: %v", d, err)
		}
	}
	reloj(VidaSesionPanel + time.Minute)
	if _, err := s.ResolverSesion(ctxb, tok, SesionPanel); err == nil {
		t.Fatal("la sesión sobrevive al máximo absoluto")
	}
	// Un token de panel no sirve como acceso de asistente, ni al revés.
	reloj(0)
	tok, a, err := s.Ingresar(ctxb, "op@muni.test", claveDePrueba, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolverSesion(ctxb, tok, SesionAsistente); err == nil {
		t.Fatal("la sesión del panel sirvió como acceso de asistente")
	}
	// Desactivar a la persona corta sus sesiones.
	if err := s.CerrarSesion(ctxb, a); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolverSesion(ctxb, tok, SesionPanel); err == nil {
		t.Fatal("la sesión cerrada sigue abierta")
	}
}

func TestAuditoria_CadenaYManipulacion(t *testing.T) {
	s := nuevaPrueba(t)
	usuarioDePrueba(t, s, "admin@muni.test", "", RolArea{Area: TodasLasAreas, Rol: RolAdministrador})
	usuarioDePrueba(t, s, "op@muni.test", "", RolArea{Area: "Obras públicas", Rol: RolOperador})
	admin, op := actorDePrueba(t, s, "admin@muni.test"), actorDePrueba(t, s, "op@muni.test")
	bache := reclamoDePrueba(t, s, "bache", "San Martín 100", vecina)
	if _, err := s.AgregarNota(ctxb, op, CasoReclamo, bache, "Primera nota"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CambiarEstadoReclamoComo(ctxb, op, bache, ReclamoAsignado, "Lo tomamos"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CargarReclamo(ctxb, op, perfil.NuevoReclamo{Categoria: "bache", Descripcion: "Pozo en la esquina", Direccion: "Mitre 20",
		Vecino: perfil.Vecino{Nombre: "Rosa Díaz", DNI: "30111222", Telefono: "3511234567"}}, CanalTelefono); err != nil {
		t.Fatal(err)
	}

	v, err := s.VerificarAuditoria(ctxb, admin)
	if err != nil || !v.Integra || v.Filas < 4 {
		t.Fatalf("cadena sana: %+v %v", v, err)
	}
	pag, err := s.ListarAuditoria(ctxb, admin, FiltroAuditoria{})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range pag.Filas {
		for _, dato := range []string{"30111222", "3511234567", "Rosa Díaz", vecina.DNI} {
			if strings.Contains(f.Antes+f.Despues, dato) {
				t.Fatalf("la auditoría guarda %q sin enmascarar: %+v", dato, f)
			}
		}
	}
	if _, err := s.VerificarAuditoria(ctxb, op); codigoDe(err) != "sin_permiso" {
		t.Fatalf("un operador verificando la auditoría: %v", err)
	}

	// La aplicación no puede cambiar ni borrar filas.
	if _, err := s.db.ExecContext(ctxb, `UPDATE auditoria SET accion='nada' WHERE id=2`); err == nil {
		t.Fatal("se pudo cambiar una fila de la auditoría")
	}
	if _, err := s.db.ExecContext(ctxb, `DELETE FROM auditoria WHERE id=2`); err == nil {
		t.Fatal("se pudo borrar una fila de la auditoría")
	}

	// Alguien con acceso a la base saca los triggers y cambia una fila: la
	// verificación dice dónde se rompió.
	if _, err := s.db.ExecContext(ctxb, `DROP TRIGGER auditoria_sin_cambios`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctxb, `UPDATE auditoria SET actor_nombre='Otra persona' WHERE id=2`); err != nil {
		t.Fatal(err)
	}
	v, err = s.VerificarAuditoria(ctxb, admin)
	if err != nil || v.Integra || v.RotaEn != 2 {
		t.Fatalf("una fila cambiada tiene que romper la cadena en la 2: %+v %v", v, err)
	}

	// Borrar una fila del medio también se detecta.
	s2 := nuevaPrueba(t)
	usuarioDePrueba(t, s2, "admin@muni.test", "", RolArea{Area: TodasLasAreas, Rol: RolAdministrador})
	usuarioDePrueba(t, s2, "op@muni.test", "", RolArea{Area: "Obras públicas", Rol: RolOperador})
	admin2, op2 := actorDePrueba(t, s2, "admin@muni.test"), actorDePrueba(t, s2, "op@muni.test")
	b2 := reclamoDePrueba(t, s2, "bache", "San Martín 100", vecina)
	for _, n := range []string{"uno", "dos", "tres"} {
		if _, err := s2.AgregarNota(ctxb, op2, CasoReclamo, b2, n); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s2.db.ExecContext(ctxb, `DROP TRIGGER auditoria_sin_borrado`); err != nil {
		t.Fatal(err)
	}
	var medio int64
	if err := s2.db.QueryRowContext(ctxb, `SELECT id FROM auditoria WHERE accion='nota_interna' ORDER BY id LIMIT 1 OFFSET 1`).Scan(&medio); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.db.ExecContext(ctxb, `DELETE FROM auditoria WHERE id=?`, medio); err != nil {
		t.Fatal(err)
	}
	if v, err := s2.VerificarAuditoria(ctxb, admin2); err != nil || v.Integra {
		t.Fatalf("una fila borrada tiene que romper la cadena: %+v %v", v, err)
	}
}

func TestTablero_ConDatosConocidos(t *testing.T) {
	s := nuevaPrueba(t)
	t0 := s.Ahora()
	reloj := func(dias float64) {
		s.FijarReloj(func() time.Time { return t0.Add(time.Duration(dias * 24 * float64(time.Hour))) })
	}
	// Cinco luminarias resueltas en 1, 2, 3, 4 y 10 días, con plazo de 3
	// días: mediana 3, p90 10 (rango más cercano), 3 de 5 en plazo.
	var nums []string
	for i := range 7 {
		reloj(0)
		n := reclamoDePrueba(t, s, "luminaria", "Belgrano "+itoaPrueba(100+i), perfil.Vecino{})
		vence := t0.AddDate(0, 0, 3).In(s.loc).Format(formatoDia)
		if _, err := s.db.ExecContext(ctxb, `UPDATE reclamos SET fecha_estimada=? WHERE numero=?`, vence, n); err != nil {
			t.Fatal(err)
		}
		nums = append(nums, n)
	}
	for i, dias := range []float64{1, 2, 3, 4, 10} {
		reloj(dias - 0.5)
		if _, err := s.CambiarEstadoReclamo(ctxb, nums[i], ReclamoAsignado, "Alumbrado", ""); err != nil {
			t.Fatal(err)
		}
		reloj(dias)
		if _, err := s.CambiarEstadoReclamo(ctxb, nums[i], ReclamoResuelto, "Alumbrado", "Listo"); err != nil {
			t.Fatal(err)
		}
	}
	reloj(1)
	if _, err := s.CambiarEstadoReclamo(ctxb, nums[5], ReclamoRechazado, "Alumbrado", "Es de la empresa de energía"); err != nil {
		t.Fatal(err)
	}
	// nums[6] queda abierto y vence.
	reloj(12)
	reclamoDePrueba(t, s, "bache", "San Martín 1", perfil.Vecino{})

	usuarioDePrueba(t, s, "luz@muni.test", "", RolArea{Area: "Alumbrado", Rol: RolConsulta})
	a := actorDePrueba(t, s, "luz@muni.test")
	tab, err := s.ArmarTableroGestion(ctxb, a, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(tab.PorArea) != 1 || tab.PorArea[0].Area != "Alumbrado" {
		t.Fatalf("el tablero de un área trae solo esa área: %+v", tab.PorArea)
	}
	x := tab.PorArea[0]
	if x.Ingresados != 7 || x.Resueltos != 5 || x.Rechazados != 1 || x.Abiertos != 1 || x.Vencidos != 1 {
		t.Fatalf("conteos: %+v", x)
	}
	if x.MedianaDias == nil || *x.MedianaDias != 3 || x.P90Dias == nil || *x.P90Dias != 10 {
		t.Fatalf("mediana %v y p90 %v, se esperaban 3 y 10", x.MedianaDias, x.P90Dias)
	}
	if x.ConPlazo != 5 || x.EnPlazo != 3 || x.PctEnPlazo == nil || *x.PctEnPlazo != 60 {
		t.Fatalf("en plazo: %d de %d (%v), se esperaban 3 de 5 (60)", x.EnPlazo, x.ConPlazo, x.PctEnPlazo)
	}
	if tab.Total.Ingresados != 7 {
		t.Fatalf("el total no puede incluir otras áreas: %+v", tab.Total)
	}
	var b strings.Builder
	if err := CSVTablero(&b, tab); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(b.String(), "\uFEFF") || !strings.Contains(b.String(), ";3;10;") && !strings.Contains(b.String(), ";3;10") {
		t.Fatalf("CSV del tablero: %q", b.String())
	}
}

func TestPanel_OperadorCuadrillaYClaveTemporal(t *testing.T) {
	s := nuevaPrueba(t)
	usuarioDePrueba(t, s, "admin@muni.test", "", RolArea{Area: TodasLasAreas, Rol: RolAdministrador})
	usuarioDePrueba(t, s, "op@muni.test", "", RolArea{Area: "Obras públicas", Rol: RolOperador})
	usuarioDePrueba(t, s, "cuad@muni.test", "obras-1", RolArea{Area: "Obras públicas", Rol: RolCuadrilla})
	bache := reclamoDePrueba(t, s, "bache", "San Martín 100", vecina)
	luz := reclamoDePrueba(t, s, "luminaria", "Belgrano 200", vecina)
	h := API(s, "")

	// Operador: ve su área, no la ajena; las acciones exigen el token CSRF.
	op := nuevoClienteHTTP(t, h)
	if r := op.ingresarPanel("op@muni.test", claveDePrueba); r.StatusCode != 303 {
		t.Fatalf("ingreso: %d", r.StatusCode)
	}
	if c, b := op.pagina("/panel/bandeja"); c != 200 || !strings.Contains(b, bache) || strings.Contains(b, luz) {
		t.Fatalf("bandeja del operador: %d", c)
	}
	if c, _ := op.pagina("/panel/reclamos/" + luz); c != 403 {
		t.Fatalf("ficha de otra área: %d", c)
	}
	nota := url.Values{"texto": {"Revisar el desagüe"}}
	if r := op.formulario("/panel/reclamos/"+bache+"/nota", nota, nil); r.StatusCode != 403 {
		t.Fatalf("acción sin token CSRF: %d", r.StatusCode)
	}
	nota.Set("csrf", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if r := op.formulario("/panel/reclamos/"+bache+"/nota", nota, nil); r.StatusCode != 403 {
		t.Fatalf("acción con token CSRF falso: %d", r.StatusCode)
	}
	nota.Set("csrf", op.csrf("/panel/reclamos/"+bache))
	if r := op.formulario("/panel/reclamos/"+bache+"/nota", nota, map[string]string{"Sec-Fetch-Site": "cross-site"}); r.StatusCode != 403 {
		t.Fatalf("acción desde otro sitio: %d", r.StatusCode)
	}
	if r := op.formulario("/panel/reclamos/"+bache+"/nota", nota, nil); r.StatusCode != 303 {
		t.Fatalf("nota con token: %d %s", r.StatusCode, op.ultimo)
	}
	if _, b := op.pagina("/panel/reclamos/" + bache); !strings.Contains(b, "Revisar el desagüe") {
		t.Fatal("la nota no aparece en la ficha")
	}
	// El token de una sesión no sirve en otra.
	otro := nuevoClienteHTTP(t, h)
	otro.ingresarPanel("op@muni.test", claveDePrueba)
	if r := otro.formulario("/panel/reclamos/"+bache+"/nota", nota, nil); r.StatusCode != 403 {
		t.Fatalf("token CSRF de otra sesión: %d", r.StatusCode)
	}
	// Crear la orden para la cuadrilla.
	orden := url.Values{"cuadrilla": {"obras-1"}, "notas": {"Asfalto frío"}, "csrf": {op.csrf("/panel/reclamos/" + bache)}}
	if r := op.formulario("/panel/reclamos/"+bache+"/orden", orden, nil); r.StatusCode != 303 {
		t.Fatalf("orden: %d %s", r.StatusCode, op.ultimo)
	}

	// Cuadrilla: ve su orden, no puede rechazar y cierra desde su vista.
	cu := nuevoClienteHTTP(t, h)
	cu.ingresarPanel("cuad@muni.test", claveDePrueba)
	c, b := cu.pagina("/panel/cuadrilla")
	if c != 200 || !strings.Contains(b, bache) || !strings.Contains(b, "Asfalto frío") {
		t.Fatalf("vista de cuadrilla: %d", c)
	}
	rech := url.Values{"estado": {ReclamoRechazado}, "detalle": {"no"}, "csrf": {cu.csrf("/panel/cuadrilla")}}
	if r := cu.formulario("/panel/reclamos/"+bache+"/estado", rech, nil); r.StatusCode == 303 {
		t.Fatal("la cuadrilla rechazó un reclamo desde el panel")
	}
	if f, _ := s.VerReclamo(ctxb, ActorSistemaInterno("prueba"), bache); f.Estado == ReclamoRechazado {
		t.Fatal("el reclamo quedó rechazado")
	}
	ords, err := s.ListarOrdenes(ctxb, bache)
	if err != nil || len(ords) != 1 {
		t.Fatalf("órdenes: %v %v", ords, err)
	}
	cerrar := url.Values{"resultado": {ResultadoRealizada}, "notas": {"Bacheado"}, "desde": {"cuadrilla"}, "csrf": {cu.csrf("/panel/cuadrilla")}}
	if r := cu.formulario("/panel/ordenes/"+itoaPrueba(int(ords[0].ID))+"/cerrar", cerrar, nil); r.StatusCode != 303 {
		t.Fatalf("cerrar orden: %d %s", r.StatusCode, cu.ultimo)
	}
	if c, _ := cu.pagina("/panel/usuarios"); c != 403 {
		t.Fatalf("la cuadrilla no administra usuarios: %d", c)
	}

	// Alta con clave temporal: hasta cambiarla, todo lleva a /panel/clave.
	if _, err := s.CrearUsuario(ctxb, actorDePrueba(t, s, "admin@muni.test"), NuevoUsuario{Email: "nuevo@muni.test", Nombre: "Nuevo",
		Clave: "temporal-1234", DebeCambiarClave: true, Roles: []RolArea{{Area: "Obras públicas", Rol: RolOperador}}}); err != nil {
		t.Fatal(err)
	}
	nu := nuevoClienteHTTP(t, h)
	if r := nu.ingresarPanel("nuevo@muni.test", "temporal-1234"); r.StatusCode != 303 {
		t.Fatalf("ingreso con clave temporal: %d", r.StatusCode)
	}
	r := nu.pedir("GET", "/panel/bandeja", "", nil, nil)
	if r.StatusCode != 303 || r.Header.Get("Location") != "/panel/clave" {
		t.Fatalf("con clave temporal tiene que ir a cambiarla: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	cambio := url.Values{"actual": {"temporal-1234"}, "nueva": {"mi clave nueva y larga"}, "repetir": {"mi clave nueva y larga"}, "csrf": {nu.csrf("/panel/clave")}}
	if r := nu.formulario("/panel/clave", cambio, nil); r.StatusCode != 303 {
		t.Fatalf("cambio de clave: %d %s", r.StatusCode, nu.ultimo)
	}
	if c, _ := nu.pagina("/panel/bandeja"); c != 200 {
		t.Fatalf("después de cambiar la clave: %d", c)
	}
}
