type A = i32;
type B<T> = Vec<T>;
type C<T: Clone> = Option<T>;
type D = fn(i32) -> i32;
type E<T> where T: Copy = (T, T);
