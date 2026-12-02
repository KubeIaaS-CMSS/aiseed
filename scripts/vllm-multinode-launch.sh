#!/usr/bin/env bash
# 多机推理启动脚本（参考 aiseed 实际下发的启动参数整理）
#
# 参数来源：internal/server/deploy/vllm.go（--nnodes/--node-rank/--master-addr/
# --master-port/--headless、--distributed-executor-backend mp）、sglang.go
# （--dist-init-addr）、assemble.go（默认主端口 29500）、以及 catalog 中昇腾
# 多机 spec 的 HCCL 环境变量。
#
# 用法 A —— 每台机器各跑一次：
#   NODE_RANK=0 bash scripts/vllm-multinode-launch.sh   # 主节点（对外服务）
#   NODE_RANK=1 bash scripts/vllm-multinode-launch.sh   # 从节点（headless）
#
# 用法 B —— 从主节点通过 ssh 一键拉起两台（需配置免密）：
#   NODES=(root@10.0.0.1 root@10.0.0.2) bash scripts/vllm-multinode-launch.sh --launch-all
#
# 说明：MODE=manual 时本脚本直接起引擎进程；平台部署由 aiseed 自己拼 argv，
# 这份脚本用于手工验证、排障或脱离平台直接启动。

set -euo pipefail

# ========== 集群配置（可用环境变量覆盖）==========
ENGINE="${ENGINE:-vllm}"                       # vllm 或 sglang
MODEL_PATH="${MODEL_PATH:-/model}"             # 容器内模型路径，平台默认挂载到 /model
NNODES="${NNODES:-2}"                          # 总机器数
NODE_RANK="${NODE_RANK:-0}"                    # 本机编号：主节点 0，从节点 1..
MASTER_ADDR="${MASTER_ADDR:-10.0.0.1}"         # rank 0 的计算网地址（其他 rank 连它）
MASTER_PORT="${MASTER_PORT:-29500}"            # 集合通信 rendezvous 端口，平台默认 29500
TP_SIZE="${TP_SIZE:-8}"                        # 节点内张量并行：每节点卡数
PP_SIZE="${PP_SIZE:-2}"                        # 流水线并行：阶段数 = 机器数（每节点一阶段）
API_PORT="${API_PORT:-8000}"                   # 对外 API 端口（仅 rank 0 监听）
SERVED_NAME="${SERVED_NAME:-my-model}"         # /v1 暴露的模型名
BIND_IFACE="${BIND_IFACE:-}"                   # 计算网网卡名，如 eth0；留空则自动选
MAX_MODEL_LEN="${MAX_MODEL_LEN:-524288}"       # 上下文长度，按 spec 调整
EXTRA_ARGS="${EXTRA_ARGS:-}"                   # 引擎专属参数，空格分隔，原样追加
ASCEND_ENV="${ASCEND_ENV:-0}"                  # 1=加载昇腾 set_env.sh 并注入 HCCL 参数
LAUNCH_ALL="${1:-}"
# ==============================================

# ---- 参数校验 ----
if [ "$NODE_RANK" -lt 0 ] || [ "$NODE_RANK" -ge "$NNODES" ]; then
  echo "错误：NODE_RANK($NODE_RANK) 必须在 0..$((NNODES-1)) 之间" >&2
  exit 1
fi
if [ -z "$MASTER_ADDR" ]; then
  echo "错误：MASTER_ADDR 不能为空" >&2
  exit 1
fi

# ---- 一键 ssh 拉起所有节点 ----
if [ "$LAUNCH_ALL" = "--launch-all" ]; then
  if [ "${#NODES[@]}" -ne "$NNODES" ]; then
    echo "错误：NODES 数组长度(${#NODES[@]}) 需等于 NNODES($NNODES)" >&2
    exit 1
  fi
  echo "通过 ssh 拉起 $NNODES 个节点..."
  for (( rank = 0; rank < NNODES; rank++ )); do
    host="${NODES[$rank]}"
    ssh "$host" "NODE_RANK=$rank ENGINE=$ENGINE MODEL_PATH='$MODEL_PATH' \
NNODES=$NNODES MASTER_ADDR=$MASTER_ADDR MASTER_PORT=$MASTER_PORT \
TP_SIZE=$TP_SIZE PP_SIZE=$PP_SIZE API_PORT=$API_PORT \
SERVED_NAME='$SERVED_NAME' MAX_MODEL_LEN=$MAX_MODEL_LEN \
ASCEND_ENV=$ASCEND_ENV bash '$0'" &
  done
  wait
  exit $?
fi

# ---- 解析本机计算网地址 ----
if [ -n "$BIND_IFACE" ]; then
  LOCAL_IP="$(ip -4 -o addr show dev "$BIND_IFACE" | awk '{print $4}' | cut -d/ -f1 | head -1)"
else
  LOCAL_IP="$(hostname -I | awk '{print $1}')"
fi
if [ -z "$LOCAL_IP" ]; then
  echo "警告：无法自动获取本机 IP，VLLM_HOST_IP 将使用 127.0.0.1（多机可能不通）" >&2
  LOCAL_IP="127.0.0.1"
fi

IS_LEADER=false
[ "$NODE_RANK" -eq 0 ] && IS_LEADER=true
echo "本机 rank=$NODE_RANK/$NNODES，地址=$LOCAL_IP，主节点=$MASTER_ADDR:$MASTER_PORT"

# ---- 公共环境变量 ----
# 模型已在本地，禁止运行时访问 HuggingFace
export HF_HUB_OFFLINE=1
export TRANSFORMERS_OFFLINE=1
# 多机时告诉通信库用哪块网卡，避免 Gloo 回退到 loopback
export VLLM_HOST_IP="$LOCAL_IP"
if [ -n "$BIND_IFACE" ]; then
  export GLOO_SOCKET_IFNAME="$BIND_IFACE"
  export NCCL_SOCKET_IFNAME="$BIND_IFACE"
else
  # 留空表示由 agent/运行时按主机网卡自动选择
  export GLOO_SOCKET_IFNAME=""
  export NCCL_SOCKET_IFNAME=""
fi

# ---- 昇腾环境（可选，参照 catalog 的多机 spec）----
if [ "$ASCEND_ENV" = "1" ]; then
  for script in /usr/local/Ascend/ascend-toolkit/set_env.sh \
                /usr/local/Ascend/nnal/atb/set_env.sh; do
    [ -f "$script" ] && source "$script"
  done
  export HCCL_OP_EXPANSION_MODE=AIV
  export HCCL_BUFFSIZE=1024
  export HCCL_CONNECT_TIMEOUT=1200
  export HCCL_NPU_SOCKET_PORT_RANGE=auto
  export PYTORCH_NPU_ALLOC_CONF=expandable_segments:True
fi

# ---- 组装启动命令 ----
COMMON=(
  --quantization ascend
  --trust-remote-code
  --tensor-parallel-size "$TP_SIZE"
  --pipeline-parallel-size "$PP_SIZE"
  --max-model-len "$MAX_MODEL_LEN"
  --gpu-memory-utilization 0.90
  --enable-expert-parallel
  --enable-prefix-caching
)

if [ "$ENGINE" = "vllm" ]; then
  # vLLM：mp 后端 + 显式节点协调，只有 rank 0 暴露 API（对应 vllm.go）
  MULTI=(
    --distributed-executor-backend mp
    --nnodes "$NNODES"
    --node-rank "$NODE_RANK"
    --master-addr "$MASTER_ADDR"
    --master-port "$MASTER_PORT"
  )
  CMD=(vllm serve "$MODEL_PATH" "${COMMON[@]}" "${MULTI[@]}")
  if [ "$IS_LEADER" = true ]; then
    CMD+=(--host 0.0.0.0 --port "$API_PORT" --served-model-name "$SERVED_NAME")
  else
    CMD+=(--headless)
  fi
elif [ "$ENGINE" = "sglang" ]; then
  # SGLang：用 --dist-init-addr 指定 rendezvous（对应 sglang.go）
  CMD=(python -m sglang.launch_server
    --model-path "$MODEL_PATH"
    --tp "$TP_SIZE"
    --pp "$PP_SIZE"
    --nnodes "$NNODES"
    --node-rank "$NODE_RANK"
    --dist-init-addr "$MASTER_ADDR:$MASTER_PORT"
    --host 0.0.0.0
    --port "$API_PORT"
    --served-model-name "$SERVED_NAME"
    --trust-remote-code
  )
else
  echo "错误：ENGINE 只能是 vllm 或 sglang" >&2
  exit 1
fi

# 追加用户自定义参数
if [ -n "$EXTRA_ARGS" ]; then
  read -r -a extra <<< "$EXTRA_ARGS"
  CMD+=("${extra[@]}")
fi

echo "启动：${CMD[*]}"
exec "${CMD[@]}"
