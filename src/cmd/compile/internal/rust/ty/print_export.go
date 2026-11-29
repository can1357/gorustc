package ty

// ConstTyped formats a const with type suffixes on its values (rustc
// pretty_print_const with print_types = true, as used by the MIR printer).
func (s PrintStyle) ConstTyped(env PrintEnv, c *Const) string {
	p := s.printer(env)
	p.printConst(c, true)
	return p.String()
}

// ScalarInt formats the scalar si as a value of type t with type suffixes
// (rustc pretty_print_const_scalar_int with print_ty = true).
func (s PrintStyle) ScalarInt(env PrintEnv, si ScalarInt, t *Ty) string {
	p := s.printer(env)
	p.printScalarInt(si, t, true)
	return p.String()
}
