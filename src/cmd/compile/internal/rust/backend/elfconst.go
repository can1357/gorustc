package backend

// ELF constants of the object writer (the subset of debug/elf it needs;
// debug/elf itself would link debug/dwarf and its tables into gorustc).

type (
	elfSectionType uint32
	elfSectionFlag uint64
	elfSymBind     uint8
	elfSymType     uint8
	elfSymVis      uint8
	elfR_X86_64    uint32
)

const elfELFMAG = "\x7fELF"

// e_ident indices and values, e_type, e_machine, e_version.
const (
	elfEI_CLASS      = 4
	elfEI_DATA       = 5
	elfEI_VERSION    = 6
	elfELFCLASS64    = 2
	elfELFDATA2LSB   = 1
	elfEV_CURRENT    = 1
	elfET_REL        = 1
	elfEM_X86_64     = 62
	elfSHN_LORESERVE = 0xff00
	elfSHN_XINDEX    = 0xffff
)

const (
	elfSHT_PROGBITS      elfSectionType = 1
	elfSHT_SYMTAB        elfSectionType = 2
	elfSHT_STRTAB        elfSectionType = 3
	elfSHT_RELA          elfSectionType = 4
	elfSHT_NOTE          elfSectionType = 7
	elfSHT_NOBITS        elfSectionType = 8
	elfSHT_INIT_ARRAY    elfSectionType = 14
	elfSHT_FINI_ARRAY    elfSectionType = 15
	elfSHT_PREINIT_ARRAY elfSectionType = 16
	elfSHT_SYMTAB_SHNDX  elfSectionType = 18
)

const (
	elfSHF_WRITE     elfSectionFlag = 0x1
	elfSHF_ALLOC     elfSectionFlag = 0x2
	elfSHF_EXECINSTR elfSectionFlag = 0x4
	elfSHF_INFO_LINK elfSectionFlag = 0x40
)

const (
	elfSTB_LOCAL  elfSymBind = 0
	elfSTB_GLOBAL elfSymBind = 1
	elfSTB_WEAK   elfSymBind = 2
)

const (
	elfSTT_NOTYPE  elfSymType = 0
	elfSTT_OBJECT  elfSymType = 1
	elfSTT_FUNC    elfSymType = 2
	elfSTT_SECTION elfSymType = 3
)

const (
	elfSTV_HIDDEN    elfSymVis = 2
	elfSTV_PROTECTED elfSymVis = 3
)

const (
	elfR_X86_64_64            elfR_X86_64 = 1
	elfR_X86_64_PC32          elfR_X86_64 = 2
	elfR_X86_64_PLT32         elfR_X86_64 = 4
	elfR_X86_64_REX_GOTPCRELX elfR_X86_64 = 42
)
