#include "berberis/backend/x86_64/local_guest_context_optimizer.h"
#include "berberis/backend/x86_64/machine_ir_builder.h"
#include "berberis/base/arena_alloc.h"
#include "berberis/guest_state/guest_addr.h"
#include "berberis/guest_state/guest_state.h"
#include <chrono>
#include <cstdio>
#include <string>
using namespace berberis;
using namespace std::chrono;
// Time the same local pass, with IR construction and diagnostics excluded.
// A new region is required each time because this pass edits it in place.
int main(int argc, char** argv) {
  const bool dump = argc == 2 && std::string(argv[1]) == "--dump-ir";
  long long total = 0, ninsns = 0;
  for (int r = 0; r < 1100; ++r) {
    Arena arena;
    x86_64::MachineIR ir(&arena);
    x86_64::MachineIRBuilder builder(&ir);
    auto* bb = ir.NewBasicBlock();
    builder.StartBasicBlock(bb);
    for (int i = 0; i < 48; ++i) {
      auto lhs = ir.AllocVReg(), rhs = ir.AllocVReg();
      builder.GenGet(lhs, GetThreadStateRegOffset(i % 8));
      builder.GenGet(rhs, GetThreadStateRegOffset((i + 1) % 8));
      builder.Gen<x86_64::AddqRegReg, x86_64::kNoSSA>(lhs, rhs, x86_64::kMachineRegFLAGS);
      builder.GenPut(GetThreadStateRegOffset((i + 2) % 8), lhs);
    }
    builder.Gen<Jump>(kNullGuestAddr);
    if (dump) {
      puts(ir.GetDebugString().c_str());
    }
    auto start = steady_clock::now();
    x86_64::RemoveLocalGuestContextAccesses(&ir);
    auto end = steady_clock::now();
    if (dump) {
      puts(ir.GetDebugString().c_str());
      return 0;
    }
    if (r >= 100) {
      total += duration_cast<nanoseconds>(end - start).count();
      ninsns += bb->insn_list().size();
    }
  }
  printf("%lld ns/block, %lld insns\n", total/1000, ninsns);
}
