新引擎实例空闲时把用不着的内存还给电脑，在 [guest] 下写 next_balloon = "off" 关闭
Idle instances on the new engine return unused memory to your PC. Set next_balloon = "off" under [guest] to disable it
