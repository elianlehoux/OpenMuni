package conformidad

import (
	"net/http"
	"strconv"
	"time"
)

// conEspera es el transporte del cliente por defecto: si el servidor contesta
// 429 (limita pedidos por dirección, como debe), espera lo que dice
// Retry-After y repite el pedido. Un 429 significa que el pedido no se
// procesó, así que repetirlo no duplica nada. La suite hace muchas llamadas
// seguidas y no tiene que fallar por un límite que el servidor cumple bien.
type conEspera struct {
	base      http.RoundTripper
	intentos  int
	maxEspera time.Duration
}

func (c conEspera) RoundTrip(req *http.Request) (*http.Response, error) {
	for i := 0; ; i++ {
		res, err := c.base.RoundTrip(req)
		if err != nil || res.StatusCode != http.StatusTooManyRequests || i+1 >= c.intentos {
			return res, err
		}
		// Sin forma de releer el cuerpo no se puede repetir.
		if req.Body != nil && req.GetBody == nil {
			return res, nil
		}
		espera := time.Second
		if s, e := strconv.Atoi(res.Header.Get("Retry-After")); e == nil && s > 0 {
			espera = time.Duration(s) * time.Second
		}
		if espera > c.maxEspera {
			return res, nil
		}
		res.Body.Close()
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-time.After(espera):
		}
		if req.GetBody != nil {
			b, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			req = req.Clone(req.Context())
			req.Body = b
		}
	}
}
