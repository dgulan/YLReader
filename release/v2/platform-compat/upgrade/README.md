# YLReader F6 R2.1 本地升级包

仅面向已安装并验收的 **F6 双 HTTPS / App-only 书源出网**，不面向 F5、RC.1、群晖或公网首装。独立外审和项目方现场授权未通过前，不在实际部署执行。

- [F6 R2 操作和回退说明](F6-R2-OPERATOR.md)
- [原 F6 镜像身份](F6-SOURCE-APP-IDENTITY.json) 和 [R2.1 App 归档身份](APP-ARCHIVE-IDENTITY.json)
- [配置示例](config.example.json) 只作结构参考；必须从现有 App Compose 标签抄录实际有序文件链，包括已经生效的 F6 镜像叠层。
- F5／F6-R1 文档是历史参考，其升级方向和 ACL 授权步骤不适用于本包。

以交付回执的 ZIP 大小和 SHA256 为准，用本包的 `extract_install.py` 解到全新 0700 目录，保持 bootstrap 0644，其他原文件 0600。App 镜像 tar 独立保存，只接受身份 JSON 的对应归档。推荐依次执行：

```sh
python3 upgrade.py --config /path/to/private-config.json plan
python3 upgrade.py --config /path/to/private-config.json backup --confirm ACTUAL_INSTANCE_UUID --confirm-downtime
python3 upgrade.py --config /path/to/private-config.json restore --confirm ACTUAL_INSTANCE_UUID --confirm-downtime
python3 upgrade.py --config /path/to/private-config.json upgrade --confirm ACTUAL_INSTANCE_UUID --confirm-downtime
```

需要回退时，用同一份配置、同一状态目录及 UUID 执行 `rollback`。单独目标使用新项目、新卷以及匹配的独立书库副本；绝不覆盖旧备份。R2.1 不执行 ACL 写入，保留原用户名列授权、数据库、账号、现有双 HTTPS 和出网配置。不要切换回 F5，不要重建现有实例。保留证据并联系项目方确认任何未知状态。
