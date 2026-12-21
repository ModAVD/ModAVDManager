package guestpatch

import "modavd/internal/playstore"

// Play r08, build ID 125abe4474cee6c228658bad2f793726. All three
// decoders already accept the HINT instructions. Do not apply the API 34
// HINT patch. TableOfTables<unsigned long, unsigned int> now stores 32-bit
// entries. For aligned ARM64 PCs, (pc & 0xfffffc)*1 is the byte offset
// ((pc >> 2) & 0x3fffff)*4. Change all readers and writers, including
// the emitted dispatch. Deliberately unaligned jumps can alias a slot:
// keep the guest.ndk_table_patch opt-out.
//
// Only the second-level and default mappings shrink, from 64 MiB to
// 16 MiB. Keep the first level (0x7b05aa), its generated mask/scale
// (0x7a484d/0x7a489f), memfd size and mapping chunks unchanged. The
// cache is created by NewForever; there is no corresponding destructor.
func playNDKTable() PlayLibrary {
	return PlayLibrary{
		Source: playstore.File{Name: "libndk_translation.so", Partition: "system", Path: "system/lib64/libndk_translation.so",
			Size: 8743696, SHA256: "addd8524d98d8d2c8844a7881b05033616f3e03098bb9eb9c9c62a699e6ddd0e"},
		GuestPath: "/system/lib64/libndk_translation.so",
		FixSHA256: "fb465e611d17b41f4335a51a1f624a77b9eba10f1f3da4f4c26447e24504cb35",
		edits: []playEdit{
			// ExecuteGuest
			{0x3a7922, "4181e6ffffff00", "4181e6fcffff00"},
			{0x3a7946, "428b34b0", "428b3430"},
			// TableOfTables::AllocateIfNecessary
			{0x3a7a54, "be00000004", "be00000001"},
			// berberis_GetDispatchAddress
			{0x3a8f9b, "4181e7ffffff00", "4181e7fcffff00"},
			{0x3a8fba, "428b04b8", "428b0438"},
			// EmitIndirectDispatch: second mask and packed Operand scale
			// 2 -> 0, with the base and index registers intact.
			{0x7a48c4, "baffffff00", "bafcffff00"},
			{0x7a48d2, "4881c200000200", "4881c200000000"},
			// EmitDirectDispatch
			{0x7a4c61, "4181e6ffffff00", "4181e6fcffff00"},
			{0x7a4c68, "4a8d14b0", "4a8d1430"},
			// NewForever<TranslationCache>: default mapping and mprotect
			{0x7b057b, "be00000004", "be00000001"},
			{0x7b05d1, "be00000004", "be00000001"},
			// AddAndLockForTranslation
			{0x7b06f4, "81e1ffffff00", "81e1fcffff00"},
			{0x7b06fa, "4c8d3488", "4c8d3408"},
			// AddAndLockForWrapping
			{0x7b0eea, "81e1ffffff00", "81e1fcffff00"},
			{0x7b0ef0, "488d0488", "488d0408"},
			// InitVirtualGuestCallFrameReturnAddress (atomic cmpxchg)
			{0x7b19f3, "4181e6ffffff00", "4181e6fcffff00"},
			{0x7b1a1e, "f0420fb134b2", "f0420fb13432"},
		},
	}
}
