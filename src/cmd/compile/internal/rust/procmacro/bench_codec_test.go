package procmacro

// Codec entry points for the offline replay benchmarks.

func benchEncode(srv *server, lib *Library, req *ExpandRequest) int {
	srv.rc = reqCtx{codec: &srv.codec, req: req}
	if err := srv.encodeExpand(lib.path, req); err != nil {
		panic(err)
	}
	srv.wbuf = cobsEncode(srv.wbuf[:0], srv.enc.buf)
	return len(srv.wbuf)
}

func benchDecode(srv *server, frame []byte) (ExpandResult, error) {
	m, ok := srv.tryDecodeFrame(frame)
	if !ok {
		panic("undecodable frame")
	}
	return srv.finish(&m.resp.expand, m.resp.msg, m.resp.failed)
}
