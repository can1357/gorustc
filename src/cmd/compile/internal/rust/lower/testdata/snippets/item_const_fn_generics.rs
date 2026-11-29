const fn add<const N: usize>(x: usize) -> usize { x + N }
const R: usize = add::<3>(1);
