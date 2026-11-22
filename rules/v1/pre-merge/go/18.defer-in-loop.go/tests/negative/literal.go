package shop

import "os"

func sizes(paths []string) map[string]int64 {
	out := map[string]int64{}
	for _, p := range paths {
		func() {
			f, err := os.Open(p)
			if err != nil {
				return
			}
			defer f.Close()
			if st, err := f.Stat(); err == nil {
				out[p] = st.Size()
			}
		}()
	}
	return out
}
