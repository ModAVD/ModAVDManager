帧生成能力探测改为后台执行，避免慢速 GPU 运行库初始化阻塞管理器读取配置。
Probe frame generation capabilities in the background to keep configuration reads responsive.
