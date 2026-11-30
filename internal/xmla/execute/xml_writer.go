package execute

import "io"

type xmlFragmentWriter interface {
	WriteString(string) (int, error)
	WriteByte(byte) error
}

type streamingXMLWriter struct {
	out io.Writer
	err error
}

func newStreamingXMLWriter(out io.Writer) *streamingXMLWriter {
	return &streamingXMLWriter{out: out}
}

func (w *streamingXMLWriter) WriteString(value string) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	n, err := io.WriteString(w.out, value)
	if err != nil {
		w.err = err
	}
	return n, err
}

func (w *streamingXMLWriter) WriteByte(value byte) error {
	if w.err != nil {
		return w.err
	}
	_, err := w.out.Write([]byte{value})
	if err != nil {
		w.err = err
	}
	return err
}

func (w *streamingXMLWriter) Err() error {
	return w.err
}
