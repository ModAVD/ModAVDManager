帧生成能力探测改为后台执行，避免慢速 GPU 运行库初始化阻塞管理器读取配置。
Frame generation capability probing now runs in the background, preventing slow GPU runtime initialization from blocking configuration reads.
