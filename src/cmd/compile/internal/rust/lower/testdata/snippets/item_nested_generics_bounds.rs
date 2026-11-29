trait Graph { type Node: Clone + Eq; type Edge; fn edges(&self, n: &Self::Node) -> Vec<Self::Edge>; }
fn walk<G: Graph>(g: &G, start: G::Node) -> usize where G::Edge: Copy { g.edges(&start).len() }
