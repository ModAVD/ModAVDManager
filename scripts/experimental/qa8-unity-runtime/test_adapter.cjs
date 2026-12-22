'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const source = fs.readFileSync(path.join(__dirname, 'adapter.js'), 'utf8');
function mock({protectedModule = false, incorrectOwner = false, rejectSet = false} = {}) {
  let rate = 30;
  let writes = [];
  const unity = {base: {equals: x => x === unity.base}};
  const context = {
    rpc: {},
    Process: {
      arch: 'x64',
      enumerateModules: () => protectedModule ? [{name:'libanogs.so'}] : [{name:'libunity.so'}],
      enumerateThreads: () => [{id:1,name:'UnityMain'}],
      runOnThread: async (id, fn) => { assert.equal(id, 1); return fn(); },
      getModuleByName: name => name === 'libunity.so' ? unity : {getExportByName: n => { assert.equal(n,'il2cpp_resolve_icall'); return 'resolve'; }},
      findModuleByAddress: () => incorrectOwner ? {base:{equals:()=>false}} : unity,
      findRangeByAddress: () => ({protection:'r-x'})
    },
    Memory: {allocUtf8String: x => x},
    NativeFunction: function(address) {
      if (address === 'resolve') return signature => {
        assert.match(signature,/^UnityEngine\.Application::(?:get|set)_targetFrameRate/);
        return {isNull:()=>false,signature};
      };
      if (address.signature.includes('get_')) return ()=>rate;
      return target=>{writes.push(target); if (!rejectSet || target!==240) rate=target;};
    }
  };
  vm.runInNewContext(source, context);
  return {api:context.rpc.exports,writes,rate:()=>rate};
}
(async()=>{
  const normal = mock();
  assert.equal(await normal.api.readtarget(),30);
  const r = await normal.api.test240();
  assert.equal(r.before,30); assert.equal(r.after,240);
  assert.equal(await normal.api.restore(),30);
  assert.deepEqual(normal.writes,[240,30]);
  const guarded = mock({protectedModule:true});
  await assert.rejects(guarded.api.test240(),/Security module loaded/);
  assert.deepEqual(guarded.writes,[]);
  const owner = mock({incorrectOwner:true});
  await assert.rejects(owner.api.test240(),/Unexpected executable address/);
  assert.deepEqual(owner.writes,[]);
  const rejected = mock({rejectSet:true});
  await assert.rejects(rejected.api.test240(),/Setter rejected/);
  assert.equal(rejected.rate(),30);
  assert.deepEqual(rejected.writes,[240,30]);
  console.log('4 mocked adapter checks passed (no device access)');
})().catch(error=>{console.error(error); process.exitCode=1;});
