package adaptador

import (
	"context"
	"fmt"
)

// Listo dice si el adaptador puede atender: las bases SQL responden y, si
// hay fuente Open311, su lista de servicios contesta. Las fuentes REST y
// HTML no tienen un chequeo genérico barato y no se prueban.
func (b *Backend) Listo(ctx context.Context) error {
	for _, n := range ordenadas(b.m.dbs) {
		if err := b.m.dbs[n].PingContext(ctx); err != nil {
			return fmt.Errorf("fuente %s: %w", n, err)
		}
	}
	if b.m.o311 != nil {
		if _, err := b.categoriasOpen311(ctx); err != nil {
			return fmt.Errorf("fuente open311: %w", err)
		}
	}
	return nil
}
