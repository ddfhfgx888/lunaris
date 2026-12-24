// Lunaris 的 Pi 启动器。
// 用 Electron 自带的 Node 跑 Pi 时（ELECTRON_RUN_AS_NODE=1），这个变量会被 Pi 的子进程继承：模型让 Pi 运行的命令里
// 如果启动了任何 Electron 程序（例如 VS Code），它们也会被当成 Node 运行而坏掉。所以在加载 Pi 之前先把它删掉。
// 入口路径通过环境变量传进来（也一并删掉，不让它出现在 Pi 运行的命令的环境里）。
import { pathToFileURL } from 'node:url';

const cli = process.env.LUNARIS_PI_CLI;
if (!cli) { console.error('LUNARIS_PI_CLI 未设置'); process.exit(2); }
delete process.env.ELECTRON_RUN_AS_NODE;
delete process.env.LUNARIS_PI_CLI;
process.argv[1] = cli; // Pi 的 CLI 按 argv.slice(2) 取参数，并可能用 argv[1] 判断自己是不是入口
await import(pathToFileURL(cli).href);
