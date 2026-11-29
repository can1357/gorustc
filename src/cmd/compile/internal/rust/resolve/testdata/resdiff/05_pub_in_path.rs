mod outer {
    pub mod inner {
        pub(in crate::outer) struct Hidden;
        pub(crate) fn vis() {}
        pub(super) struct Sup;
        pub(in super::super) struct ToRoot;
    }
    pub fn names() -> (&'static str, &'static str) {
        use self::inner::{Hidden, Sup};
        (std::any::type_name::<Hidden>(), std::any::type_name::<Sup>())
    }
    pub(crate) use self::inner::ToRoot as R;
}
use outer::R as CHECK_R;
use outer::inner::vis as CHECK_V;
fn main() {
    let (h, s) = outer::names();
    println!("H={} S={}", h, s);
    println!("CHECK_R={}", std::any::type_name::<CHECK_R>());
    println!("CHECK_V={}", std::any::type_name_of_val(&CHECK_V));
}
