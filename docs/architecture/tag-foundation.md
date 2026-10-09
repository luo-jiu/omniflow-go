# 标签基座与兼容边界

更新时间：2026-10-02

## 当前结论

资源标签已收敛为资料库内的共享内容标签。当前权威契约见 [资料库标签与分页检索](library-tags.md)，节点关系见 [节点标签增量契约](node-tag-delta.md)。

- `tags` 保存定义；新资源标签以 `library_id` 为归属。
- `node_tag_rel` 保存直接标签，是节点标签的唯一事实源。
- `nodes.view_meta.tagIds` 仅为兼容投影；普通节点 metadata 更新不会再全量替换关系。
- 标签没有继承、层级、自动分类或 AI 来源语义。
- 名称检索与分页在服务端完成；标签管理、选择器、CLI、Agent 应共享库标签 API。

## 分类与旧字段

新资源标签只要求名称，可选 `dimension` 描述分类，默认 `custom`，允许中文和自由文字。现有 `genre/creator/character/series/source/language/region/technical/status` 仍可使用，但不是封闭枚举。分类首尾去空白并转小写。

`type/scope/resourceKind/targetKinds/targetKey` 是兼容字段，不再要求用户为同一个“日语”标签重复选择 ASMR、漫画和音频资源域。库资源 API 对外返回 `type=GENERAL/scope=resource/resourceKind=null/targetKinds=[]`。

旧 `FILE_TAB`、`scope=ui` 和账号标签仍保留在 `library_id IS NULL` 的旧记录中；无 `libraryId` 的历史接口仅访问这些旧记录，不能绕过库权限修改新库标签。旧消费者尚未删除之前，不直接删除相关字段与表。

## 保留但不再约束新库标签的结构

- `tag_target_kinds`：旧绑定对象字典。
- `tag_bind_policies`：旧标签适用对象策略。
- `node_resource_targets`：由节点、归档模式和媒体类型触发器维护的资源语义投影。

节点增量标签接口不再依赖上述策略拒绝普通文件或目录。资源类型仍属于节点配置，不通过标签反向决定。资源投影若用于其他功能可继续保留，但不得再次成为通用库标签的隐式硬限制。

## 别名与迁移

`tag_aliases` 仍为一标签多别名的预留结构，尚未参与当前名称检索或开放管理 API。迁移跨库副本时复制有效别名，避免遗失原有关联。

迁移必须显式选择资料库，保存旧定义快照与 ID 映射。同分类归一名称冲突不自动合并。未迁移资料库的既有绑定可按授权库关系回显，响应带 `legacy=true`；它不是新库定义，不允许新增绑定或通过库定义 API 编辑。已有绑定仍可移除。

本机验证禁止操作第一个资料库。实际迁移、索引、恢复及验证规则见 [资料库标签与分页检索](library-tags.md)。
