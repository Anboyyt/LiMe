// 运维面板入口：页面逻辑按职责拆在 ./ops/ 下，这里只负责加载入口模块。
// 构建镜像时 Dockerfile 会给本文件与 ops/*.js 的 import 路径注入版本号（?v=）。
import './ops/main.js';
