'use strict';
// One-shot, transparent, reversible diagnostic. No hooks, APK changes, or security modifications.
const security = /(?:anogs|tersafe|anticheat|anti.cheat|tss_sdk)/i;
let original = null;
function assertEnvironment() {
  if (Process.arch !== 'x64') throw Error('Unexpected ABI');
  const protectedModules = Process.enumerateModules().filter(m => security.test(m.name));
  if (protectedModules.length) throw Error('Security module loaded; stopping: ' + protectedModules.map(m => m.name).join(', '));
  const main = Process.enumerateThreads().filter(t => t.name === 'UnityMain');
  if (main.length !== 1) throw Error('Expected exactly one UnityMain thread');
  return main[0].id;
}
function methods() {
  const il2cpp = Process.getModuleByName('libil2cpp.so');
  const unity = Process.getModuleByName('libunity.so');
  const resolve = new NativeFunction(il2cpp.getExportByName('il2cpp_resolve_icall'), 'pointer', ['pointer']);
  function find(signature, registration) {
    let address = resolve(Memory.allocUtf8String(signature));
    if (address.isNull()) address = resolve(Memory.allocUtf8String(registration));
    if (address.isNull()) throw Error('Unresolved: ' + signature);
    const owner = Process.findModuleByAddress(address);
    const range = Process.findRangeByAddress(address);
    if (owner === null || !owner.base.equals(unity.base) || range === null || !range.protection.includes('x'))
      throw Error('Unexpected executable address for ' + signature);
    return address;
  }
  const getter = find('UnityEngine.Application::get_targetFrameRate()', 'UnityEngine.Application::get_targetFrameRate');
  const setter = find('UnityEngine.Application::set_targetFrameRate(System.Int32)', 'UnityEngine.Application::set_targetFrameRate');
  return { get: new NativeFunction(getter,'int',[]), set: new NativeFunction(setter,'void',['int']) };
}
async function onMain(fn) {
  const tid = assertEnvironment();
  return Process.runOnThread(tid, () => fn(methods()));
}
rpc.exports = {
  async readtarget() { return onMain(m => m.get()); },
  async test240() {
    if (original !== null) throw Error('Already changed');
    return onMain(m => {
      original = m.get();
      if (original < -1 || original > 500) { original = null; throw Error('Unexpected initial target'); }
      m.set(240);
      const target = m.get();
      if (target !== 240) {
        m.set(original);
        if (m.get() === original) original = null;
        throw Error('Setter rejected');
      }
      return {before: original, after: target};
    });
  },
  async restore() {
    if (original === null) throw Error('No recorded target');
    return onMain(m => {
      const expected = original;
      m.set(expected);
      const target = m.get();
      if (target !== expected) throw Error('Restoration not verified');
      original = null;
      return target;
    });
  }
};
