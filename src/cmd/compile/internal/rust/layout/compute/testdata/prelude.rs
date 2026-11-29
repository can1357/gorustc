// Mirrors of the standard library types used by layouts.rs, as defined in
// library/ of nightly-2026-11-08 (read by the Go test's mini parser only).

trait Send {}
trait Sync {}

#[lang = "phantom_data"]
pub struct PhantomData<T: ?Sized>;

pub struct Global;

#[repr(transparent)]
#[lang = "non_null"]
pub struct NonNull<T: ?Sized> {
    pointer: pattern_type!(*const T is !null),
}

#[repr(transparent)]
struct BoxRaw<T: ?Sized> {
    pointer: NonNull<T>,
    _marker: PhantomData<T>,
}

#[lang = "owned_box"]
pub struct Box<T: ?Sized, A = Global>(BoxRaw<T>, A);

#[lang = "unsafe_cell"]
#[repr(transparent)]
pub struct UnsafeCell<T: ?Sized> {
    value: T,
}

#[repr(transparent)]
pub struct Cell<T: ?Sized> {
    value: UnsafeCell<T>,
}

pub struct RefCell<T: ?Sized> {
    borrow: Cell<isize>,
    value: UnsafeCell<T>,
}

#[lang = "manually_drop"]
#[repr(transparent)]
pub struct ManuallyDrop<T: ?Sized> {
    value: T,
}

#[lang = "maybe_uninit"]
#[repr(transparent)]
pub union MaybeUninit<T> {
    uninit: (),
    value: ManuallyDrop<T>,
}

#[repr(C, align(2))]
struct RcInner<T: ?Sized> {
    strong: Cell<usize>,
    weak: Cell<usize>,
    value: T,
}

pub struct Rc<T: ?Sized, A = Global> {
    ptr: NonNull<RcInner<T>>,
    phantom: PhantomData<RcInner<T>>,
    alloc: A,
}

#[repr(transparent)]
pub struct UsizeNoHighBit(pattern_type!(usize is 0..=9223372036854775807));

struct RawVecInner<A = Global> {
    ptr: NonNull<u8>,
    cap: UsizeNoHighBit,
    alloc: A,
}

pub struct RawVec<T, A = Global> {
    inner: RawVecInner<A>,
    _marker: PhantomData<T>,
}

pub struct Vec<T, A = Global> {
    buf: RawVec<T, A>,
    len: usize,
}

#[lang = "String"]
pub struct String {
    vec: Vec<u8>,
}

#[repr(transparent)]
pub struct Nanoseconds(pattern_type!(u32 is 0..=999999999));

pub struct Duration {
    secs: u64,
    nanos: Nanoseconds,
}

#[lang = "Ordering"]
#[repr(i8)]
pub enum Ordering {
    Less = -1,
    Equal = 0,
    Greater = 1,
}

pub struct Ipv4Addr {
    octets: [u8; 4],
}

pub struct Ipv6Addr {
    octets: [u8; 16],
}

pub enum IpAddr {
    V4(Ipv4Addr),
    V6(Ipv6Addr),
}

pub enum CowStr {
    Borrowed(&'static str),
    Owned(String),
}

#[lang = "Option"]
pub enum Option<T> {
    None,
    Some(T),
}

pub enum Result<T, E> {
    Ok(T),
    Err(E),
}

#[repr(transparent)]
pub struct NonZeroU8(pattern_type!(u8 is 1..=255));
#[repr(transparent)]
pub struct NonZeroU16(pattern_type!(u16 is 1..=65535));
#[repr(transparent)]
pub struct NonZeroU32(pattern_type!(u32 is 1..=4294967295));
#[repr(transparent)]
pub struct NonZeroU64(pattern_type!(u64 is 1..=18446744073709551615));
#[repr(transparent)]
pub struct NonZeroUsize(pattern_type!(usize is 1..=18446744073709551615));
#[repr(transparent)]
pub struct NonZeroU128(pattern_type!(u128 is 1..=340282366920938463463374607431768211455));
#[repr(transparent)]
pub struct NonZeroI32(pattern_type!(i32 is -2147483648..=-1 | 1..=2147483647));
#[repr(transparent)]
pub struct NonZeroI8(pattern_type!(i8 is -128..=-1 | 1..=127));

#[repr(C, align(8))]
pub struct Align8<T>(T);
#[repr(C, align(1))]
pub struct Align1<T>(T);

#[repr(C)]
pub struct AtomicUsize {
    v: UnsafeCell<Align8<usize>>,
}

#[repr(C)]
pub struct AtomicBool {
    v: UnsafeCell<Align1<u8>>,
}

#[repr(C, align(2))]
struct ArcInner<T: ?Sized> {
    strong: AtomicUsize,
    weak: AtomicUsize,
    data: T,
}

pub struct Arc<T: ?Sized, A = Global> {
    ptr: NonNull<ArcInner<T>>,
    phantom: PhantomData<ArcInner<T>>,
    alloc: A,
}

#[lang = "panic_location"]
pub struct Location {
    file: &'static str,
    line: u32,
    col: u32,
}
