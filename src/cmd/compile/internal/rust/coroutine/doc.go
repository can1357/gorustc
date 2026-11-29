// Package coroutine lowers coroutine bodies (async fns and blocks, gen and
// async gen blocks, `#[coroutine]` closures, the coroutines of async
// closures) to state machines. It is a port of rustc_mir_transform's
// coroutine module: the StateTransform pass (layout of the locals saved
// across suspension points, rewriting of the body into the resume
// function, the coroutine drop shim), mir_coroutine_witnesses, the
// by-move bodies of coroutine-closures (coroutine_by_move_body_def_id) and
// the ConstructCoroutineInClosureShim shim body.
//
// Package mirxform runs the transform through the hooks this package
// installs with [Register]; mirxform does not import this package.
package coroutine
