package deploy

import (
	"bufio"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"openmuni/internal/router"
)

// raiz es la carpeta del repositorio, vista desde deploy/.
const raiz = ".."

// instruccion es una línea lógica del Dockerfile (con las continuaciones unidas).
type instruccion struct {
	nombre string // COPY, RUN, FROM...
	args   string
	etapa  int // índice del FROM al que pertenece
}

func leerDockerfile(t *testing.T) []instruccion {
	t.Helper()
	f, err := os.Open("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var (
		out    []instruccion
		actual strings.Builder
		etapa  = -1
	)
	cerrar := func() {
		l := strings.TrimSpace(actual.String())
		actual.Reset()
		if l == "" {
			return
		}
		nombre, args, _ := strings.Cut(l, " ")
		nombre = strings.ToUpper(nombre)
		if nombre == "FROM" {
			etapa++
		}
		out = append(out, instruccion{nombre: nombre, args: strings.TrimSpace(args), etapa: etapa})
	}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(l, "#") || (l == "" && actual.Len() == 0) {
			continue
		}
		if s, ok := strings.CutSuffix(l, `\`); ok {
			actual.WriteString(s + " ")
			continue
		}
		actual.WriteString(l)
		cerrar()
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	cerrar()
	return out
}

// sinOpciones separa las opciones --x=y del resto de los argumentos.
func sinOpciones(args string) (opciones map[string]string, resto []string) {
	opciones = map[string]string{}
	for _, c := range strings.Fields(args) {
		if v, ok := strings.CutPrefix(c, "--"); ok {
			k, val, _ := strings.Cut(v, "=")
			opciones[k] = val
			continue
		}
		resto = append(resto, c)
	}
	return opciones, resto
}

func leerDockerignore(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(raiz, ".dockerignore"))
	if err != nil {
		t.Fatal(err)
	}
	var pat []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			pat = append(pat, l)
		}
	}
	return pat
}

func ignorado(patrones []string, ruta string) bool {
	ruta = path.Clean(ruta)
	for _, p := range patrones {
		for r := ruta; r != "." && r != "/"; r = path.Dir(r) {
			if ok, _ := path.Match(p, r); ok {
				return true
			}
			if ok, _ := path.Match(p, path.Base(r)); ok && !strings.Contains(p, "/") {
				return true
			}
		}
	}
	return false
}

// imagen resume lo que la imagen promete y el compose usa.
type imagen struct {
	compilados   map[string]bool // binarios de go build
	instalados   map[string]bool // rutas /usr/local/bin/x de la etapa final
	copiados     map[string]bool // carpetas del repositorio copiadas a /openmuni
	entrypoint   string
	usuario      string
	baseFinal    string
	versionGo    string
	escribibles  map[string]bool
	variablesEnv map[string]bool
}

var reArg = regexp.MustCompile(`^GO_VERSION=(\d+\.\d+)(\.\d+)?$`)

func analizarDockerfile(t *testing.T) imagen {
	t.Helper()
	ins := leerDockerfile(t)
	ign := leerDockerignore(t)
	im := imagen{compilados: map[string]bool{}, instalados: map[string]bool{}, copiados: map[string]bool{},
		escribibles: map[string]bool{}, variablesEnv: map[string]bool{}}
	final := 0
	for _, i := range ins {
		final = max(final, i.etapa)
	}
	for _, i := range ins {
		switch i.nombre {
		case "ARG":
			if m := reArg.FindStringSubmatch(i.args); m != nil {
				im.versionGo = m[1]
			}
		case "FROM":
			if i.etapa == final {
				im.baseFinal = strings.Fields(i.args)[0]
			}
		case "RUN":
			if !strings.Contains(i.args, "go build") {
				continue
			}
			for _, c := range strings.Fields(i.args) {
				d, ok := strings.CutPrefix(c, "./cmd/")
				if !ok {
					continue
				}
				src, err := os.ReadFile(filepath.Join(raiz, "cmd", d, "main.go"))
				if err != nil {
					t.Errorf("RUN go build: ./cmd/%s no existe: %v", d, err)
					continue
				}
				if !strings.Contains(string(src), "\npackage main\n") && !strings.HasPrefix(string(src), "package main\n") {
					t.Errorf("./cmd/%s no es un paquete main", d)
				}
				im.compilados[d] = true
			}
		case "COPY":
			op, resto := sinOpciones(i.args)
			if len(resto) < 2 {
				t.Errorf("COPY sin origen y destino: %q", i.args)
				continue
			}
			origenes, destino := resto[:len(resto)-1], resto[len(resto)-1]
			if _, ok := op["from"]; ok {
				for _, o := range origenes {
					if b, ok := strings.CutPrefix(o, "/salida/"); ok && b != "datos" {
						if !im.compilados[b] {
							t.Errorf("COPY --from copia %s, que no se compila", o)
						}
						if i.etapa == final {
							im.instalados[path.Join(destino, b)] = true
						}
					}
				}
				if i.etapa == final && op["chown"] != "" {
					im.escribibles[destino] = true
				}
				continue
			}
			for _, o := range origenes {
				if _, err := os.Stat(filepath.Join(raiz, o)); err != nil {
					t.Errorf("COPY %s: no existe en el repositorio", o)
				}
				if ignorado(ign, o) {
					t.Errorf("COPY %s: .dockerignore lo deja afuera del contexto", o)
				}
				if i.etapa == final && strings.HasPrefix(destino, "/openmuni/") {
					im.copiados[strings.TrimPrefix(destino, "/openmuni/")] = true
				}
			}
		case "USER":
			if i.etapa == final {
				im.usuario = i.args
			}
		case "ENTRYPOINT":
			var v []string
			if err := yaml.Unmarshal([]byte(i.args), &v); err != nil || len(v) == 0 {
				t.Errorf("ENTRYPOINT tiene que ir en forma de lista: %q", i.args)
				continue
			}
			im.entrypoint = v[0]
		case "ENV":
			for _, c := range strings.Fields(i.args) {
				if k, _, ok := strings.Cut(c, "="); ok {
					im.variablesEnv[k] = true
				}
			}
		}
	}
	return im
}

func TestDockerfile(t *testing.T) {
	im := analizarDockerfile(t)
	for _, b := range []string{"openmuni-plataforma", "openmuni-router", "openmuni-adaptador"} {
		if !im.compilados[b] || !im.instalados["/usr/local/bin/"+b] {
			t.Errorf("la imagen no trae %s", b)
		}
	}
	if !im.instalados[im.entrypoint] {
		t.Errorf("ENTRYPOINT %q no es un binario de la imagen", im.entrypoint)
	}
	if !strings.Contains(im.baseFinal, "distroless/static") && im.baseFinal != "scratch" {
		t.Errorf("la etapa final tiene que ser distroless/static o scratch, es %q", im.baseFinal)
	}
	if u := strings.Split(im.usuario, ":")[0]; u == "" || u == "0" || u == "root" {
		t.Errorf("la imagen corre como root (USER %q)", im.usuario)
	}
	for _, d := range []string{"semillas", "config", "conectores"} {
		if !im.copiados[d] {
			t.Errorf("la imagen no copia %s/", d)
		}
	}
	if !im.escribibles["/datos"] {
		t.Error("/datos tiene que pertenecer al usuario de la imagen")
	}
	// La versión de Go de la imagen tiene que coincidir con go.mod.
	mod, err := os.ReadFile(filepath.Join(raiz, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^go (\d+\.\d+)`).FindSubmatch(mod)
	if m == nil || string(m[1]) != im.versionGo {
		t.Errorf("GO_VERSION %q no coincide con go.mod (%s)", im.versionGo, m)
	}
}

// servicio es la parte del compose que se revisa.
type servicio struct {
	Entrypoint  []string          `yaml:"entrypoint"`
	Command     []string          `yaml:"command"`
	Environment map[string]string `yaml:"environment"`
	Volumes     []string          `yaml:"volumes"`
	Ports       []string          `yaml:"ports"`
	DependsOn   []string          `yaml:"depends_on"`
	ReadOnly    bool              `yaml:"read_only"`
	Build       struct {
		Context    string `yaml:"context"`
		Dockerfile string `yaml:"dockerfile"`
	} `yaml:"build"`
}

var reBandera = regexp.MustCompile(`flag\.(?:String|Bool|Int|Duration|Float64|Uint)\("([a-z0-9-]+)"`)

// banderas lee las banderas que declara cmd/<bin>/main.go y su fuente.
func banderas(t *testing.T, bin string) (map[string]bool, string) {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(raiz, "cmd", bin, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, m := range reBandera.FindAllSubmatch(src, -1) {
		out[string(m[1])] = true
	}
	return out, string(src)
}

// rutaRepo traduce una ruta de la imagen (/openmuni/x) a la del repositorio.
func rutaRepo(im imagen, p string) (string, bool) {
	r, ok := strings.CutPrefix(p, "/openmuni/")
	if !ok {
		return "", false
	}
	if !im.copiados[strings.Split(r, "/")[0]] {
		return r, false
	}
	return r, true
}

func TestDockerCompose(t *testing.T) {
	im := analizarDockerfile(t)
	b, err := os.ReadFile("docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Services map[string]servicio `yaml:"services"`
		Volumes  map[string]any      `yaml:"volumes"`
	}
	if err := yaml.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	for _, req := range []string{"plataforma", "router", "adaptador"} {
		if _, ok := c.Services[req]; !ok {
			t.Errorf("falta el servicio %s", req)
		}
	}
	puertos := map[string]string{} // servicio → puerto interno
	for nombre, s := range c.Services {
		t.Run(nombre, func(t *testing.T) {
			if s.Build.Context == "" || s.Build.Dockerfile == "" {
				t.Fatal("falta build.context/dockerfile (¿se perdió el ancla x-imagen?)")
			}
			if _, err := os.Stat(filepath.Join(s.Build.Context, s.Build.Dockerfile)); err != nil {
				t.Errorf("build: %v", err)
			}
			if !s.ReadOnly {
				t.Error("el contenedor tiene que tener la raíz de solo lectura")
			}
			ep := im.entrypoint
			if len(s.Entrypoint) > 0 {
				ep = s.Entrypoint[0]
			}
			if !im.instalados[ep] {
				t.Fatalf("entrypoint %q no está en la imagen", ep)
			}
			bin := path.Base(ep)
			fl, src := banderas(t, bin)
			args := s.Command
			if len(s.Entrypoint) == 0 && args == nil {
				args = []string{"-semilla", "/openmuni/semillas/libertador-san-martin.json"}
			}
			for _, a := range args {
				if f, ok := strings.CutPrefix(a, "-"); ok && !fl[strings.SplitN(f, "=", 2)[0]] {
					t.Errorf("%s no tiene la bandera %s", bin, a)
				}
			}
			usaEntorno := strings.Contains(src, "entorno.Aplicar")
			for k, v := range s.Environment {
				if strings.HasPrefix(k, "OPENMUNI_") {
					f := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(k, "OPENMUNI_"), "_", "-"))
					if !(usaEntorno && fl[f]) && !strings.Contains(src, `"`+k+`"`) {
						t.Errorf("%s no lee %s", bin, k)
					}
				}
				if strings.HasPrefix(v, "/openmuni/") {
					r, ok := rutaRepo(im, v)
					if !ok {
						t.Errorf("%s=%s: la imagen no copia esa carpeta", k, v)
					} else if _, err := os.Stat(filepath.Join(raiz, r)); err != nil {
						t.Errorf("%s=%s: %v", k, v, err)
					}
				}
			}
			for _, a := range args {
				if strings.HasPrefix(a, "/openmuni/") {
					if r, ok := rutaRepo(im, a); !ok {
						t.Errorf("%s: la imagen no copia esa carpeta", a)
					} else if _, err := os.Stat(filepath.Join(raiz, r)); err != nil {
						t.Errorf("%s: %v", a, err)
					}
				}
			}
			for _, v := range s.Volumes {
				partes := strings.Split(v, ":")
				if len(partes) < 2 {
					t.Errorf("volumen %q sin destino", v)
					continue
				}
				if _, ok := c.Volumes[partes[0]]; !ok {
					t.Errorf("volumen %q no declarado", partes[0])
				}
				if !im.escribibles[partes[1]] {
					t.Errorf("volumen montado en %s, que no es del usuario de la imagen", partes[1])
				}
			}
			for _, d := range s.DependsOn {
				if _, ok := c.Services[d]; !ok {
					t.Errorf("depende de %q, que no existe", d)
				}
			}
			addr := s.Environment["OPENMUNI_ADDR"]
			if i := slices.Index(args, "-addr"); i >= 0 && i+1 < len(args) {
				addr = args[i+1]
			}
			_, puerto, err := net.SplitHostPort(addr)
			if err != nil {
				t.Fatalf("dirección %q: %v", addr, err)
			}
			puertos[nombre] = puerto
			for _, p := range s.Ports {
				if !strings.HasPrefix(p, "127.0.0.1:") {
					t.Errorf("puerto %q publicado fuera de 127.0.0.1", p)
				}
				if !strings.HasSuffix(p, ":"+puerto) {
					t.Errorf("puerto %q no apunta a %s", p, puerto)
				}
			}
		})
	}
	// El registro del router apunta a servicios y puertos del compose.
	ruta, ok := rutaRepo(im, c.Services["router"].Environment["OPENMUNI_REGISTRO"])
	if !ok {
		t.Fatal("el router no tiene OPENMUNI_REGISTRO dentro de la imagen")
	}
	reg, err := router.LeerRegistro(filepath.Join(raiz, ruta))
	if err != nil {
		t.Fatalf("%s: %v", ruta, err)
	}
	for _, o := range reg.Filtrar("", "") {
		u, err := url.Parse(o.MCP)
		if err != nil {
			t.Fatal(err)
		}
		p, ok := puertos[u.Hostname()]
		if !ok {
			t.Errorf("%s: %s no es un servicio del compose", o.ID, u.Hostname())
		} else if u.Port() != p {
			t.Errorf("%s: puerto %s, el servicio escucha en %s", o.ID, u.Port(), p)
		}
	}
}
