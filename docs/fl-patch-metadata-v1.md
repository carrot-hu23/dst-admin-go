# FL 补丁配置元数据 v1

面向其他补丁作者的可下载完整说明与嵌入示例位于配套前端 `public/misc/performance-patch-format-v1.md`，页面提供“性能补丁约定格式下载”。其中明确固定文件名、单一补丁槽位、版本节、元数据节和加载环境约定。

面板与 `D:/Dev/Lua-Server` 约定：从补丁 `.so` 的只读 ELF 节 `.fl_patch_metadata` 读取 UTF-8 JSON，不执行补丁代码。节可以包含一个末尾 NUL，最大 1 MiB。

```json
{
  "format_version": 1,
  "default_config": "enabled = true\n",
  "schema": [
    {
      "key": "enabled", "group": "global", "type": "bool",
      "label": "补丁总开关", "default": "true",
      "description": "控制补丁功能是否执行。",
      "category": "advanced", "recommended": true
    }
  ],
  "aliases": {},
  "retired_keys": []
}
```

- `default_config` 为完整通用配置模板，UTF-8、不超过 128 KiB。`schema` 最多 256 项；`default` 始终为字符串，模板显式配置值须与它一致。
- 必需字段：`key`、`group`、`type`、`label`、`default`。`group` 支持 `global/native/lua/advanced`；`type` 支持布尔、非负 32 位整数、文本，对应 `bool/number/text`。
- 展示属性：`description`、`category`（`unchanged/behavior/advanced`）、`recommended`（布尔）、`placement`（`top`）、`readonly`、`secret`、`omit_if_empty`。
- 取值属性：整数的 `min/max`；文本枚举的 `options: [{value,label}]`。后端同样按这些取值约束校验，不能只改前端控件。
- `aliases` 将旧键映射至当前 schema 键；`retired_keys` 允许保留旧布尔键。元数据未声明的普通键被拒绝；现有迁移分片地址语法和固定 CPU 配置文件限制保留。
- 元数据生成以补丁项目的 `fl_server_patch.schema.json` 和 `fl_server_patch.conf` 为来源，和 `.so` 一起发布。ZIP 可额外携带根目录或 `fl_server_patch/` 下的 `.md`、`.txt`、`.log` 文件（扩展名不区分大小写）；这些附带文件仅用于随包分发，直接跳过内容，不读取、不解压、不写入游戏目录，不限制单文件解压后大小；仍须通过路径、普通文件和符号链接检查，计入最多 16 个 ZIP 条目，且 ZIP 上传总大小仍不超过 64 MiB。两份配置仍各不超过 128 KiB。ZIP 无需新增配置文件；候选库的元数据及默认模板在安装前读取并校验。
- 已有主配置和 CPU 配置保持原样，不自动合并或覆盖；显示缺省值、恢复默认、保存校验以当前补丁提供的数据为准。
- 没有有效元数据时，页面仅提供安装 / 更新入口，不显示配置、加载开关或进程状态；面板不内置 schema、说明或默认模板。没有元数据的旧库仍可安装，随包配置只检查文本格式，不生成默认配置；现有文件保留。损坏或未知格式版本的元数据明确报错，不能静默当作旧库安装或使用。
- 该约定覆盖现有类型的新增或调整；新的控件类型、配置语法或格式升级仍需面板支持。

补丁生产者由 DST-LUA-Server 项目负责，面板读取方由本项目和 `dst-manage-web2` 负责。此次仅实现及静态检查，未构建、接口测试、打包或部署。
