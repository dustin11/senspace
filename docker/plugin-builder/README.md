# 插件构建镜像

在同时包含 `senspace`、`senspace-web` 的工作区根目录构建：

```sh
docker build -f senspace/docker/plugin-builder/Dockerfile -t senspace/plugin-builder:latest .
```

镜像先安装前端锁定依赖并执行 `yarn prepare:display-prebuilder`，再将生成工具复制到运行阶段。部署脚本和 ldev 共用此流程，Docker 缓存负责复用未变化的构建步骤。

构建阶段使用以下前端脚本与性能门禁配置。最终阶段只接收生成工具，需要的共享运行时代码与静态渲染门禁已打包在工具中。

- `prepare-display-prebuilder.mjs` 打包生成工具。
- `resource-program-build.mjs` 生成载具公共程序、地面和飞行控制器，提供与内置插件一致的导入规则。
- `builtin-artifact-build-plugin.mjs` 生成时替换浏览器产物索引，避免依赖已有产物。
- `plugin-prebuild-source.mjs` 静态识别插件入口的 `prebuild()`。
- `plugin-artifact-compression.mjs` 生成程序和显示资源的 gzip、Brotli 分发副本。
- `audit-plugin-render-budget.mjs` 与 `plugin-render-budget.test.json` 在 `prebuild()` 产出显示包后即时执行静态渲染性能门禁，存在 `ERROR` 级硬违规时以 `RENDER_BUDGET_GATE_FAILED` 阻断发布并输出结构化修复明细（不写入 `runtime-manifest.json`）。

## 载具发布包

源清单中的可选字段 `resourceProgram.vehicle` 取值为 `ground` 或 `air`。构建器将对应控制器写入精简后的沙箱入口，另存公共程序为 `runtime/shared-<sha256>.js`。未声明此字段的插件沿用单入口程序。

发布清单的 `resourceProgram.sharedSha256`、入口首行的 `// shared-sha256:<sha256>` 和公共文件内容必须一致。各发布目录保留独立副本，同一页面按摘要复用已校验的源码和正在下载的请求，每个插件仍在自己的沙箱中执行。修改公共程序后需重建构建镜像并重新发布相关插件。旧版本的产物保持不变。

## 显示预构建

`display-prebuilder.mjs` 不纳入 Git。需要本地运行工具时，在前端目录执行 `yarn prepare:display-prebuilder`；本地文件无需复制进镜像构建上下文。

它是后端插件发布使用的共享预构建工具，封装插件 SDK、Three.js、TypeScript 静态解析及 CPU 几何编译能力。`build-plugin.mjs` 仅构建 `resources-v1` 插件包（缺少 `runtime: "resources-v1"` 或 `resourceProgram.entry` 的包直接以 `UNSUPPORTED_RUNTIME` 拒绝），自动 external 宿主 Worker 注入的 `three`、`three-mesh-bvh`、`@senspace/plugin-framework/resources`（含 `resources/kit`、`resources/media-kit`、`resources/spatial/*`）、`spaceAnchor`、`spatialProfile` 与 `spatialProfileSnapshot`；对声明了静态 `prebuild()` 的双入口插件，使用 `display-prebuilder.mjs` 生成显示几何包、首显入口和压缩副本，再写入该插件版本的发布目录与清单。没有静态预构建入口的单入口插件只正常打包，不执行入口模块。

它不收集所有插件的实现或模型数据，新增插件通常不会使这个文件变大；增加的是该插件自己的代码包与显示资源。工具的体积主要来自 TypeScript 解析器、Three.js 及共享框架代码，只有共享 SDK、预构建逻辑或打包依赖发生变化时，体积才可能变化。
