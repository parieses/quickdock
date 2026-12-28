<script setup lang="ts">
/** 手绘木鱼 SVG：圆雕檀木鱼身 + 鱼嘴开口 + 鱼鳞卷尾雕纹 + 木槌；hit 时播放敲击动画 */
defineProps<{ hit?: boolean }>()
</script>

<template>
  <svg class="muyu-art" :class="{ hit }" viewBox="0 0 120 104" aria-hidden="true" focusable="false">
    <defs>
      <radialGradient id="qdMuyuWood" cx="36%" cy="28%" r="76%">
        <stop offset="0%" stop-color="#dfa86b" />
        <stop offset="42%" stop-color="#bb7b40" />
        <stop offset="82%" stop-color="#8a5227" />
        <stop offset="100%" stop-color="#5d3417" />
      </radialGradient>
      <linearGradient id="qdMuyuStick" x1="0%" y1="0%" x2="100%" y2="100%">
        <stop offset="0%" stop-color="#c88c52" />
        <stop offset="60%" stop-color="#966034" />
        <stop offset="100%" stop-color="#6c4121" />
      </linearGradient>
      <linearGradient id="qdMuyuSlit" x1="0%" y1="0%" x2="0%" y2="100%">
        <stop offset="0%" stop-color="#231106" />
        <stop offset="100%" stop-color="#4a2712" />
      </linearGradient>
    </defs>

    <g class="muyu-fish">
      <!-- 木鱼主体 -->
      <ellipse cx="52" cy="59" rx="41" ry="31" fill="url(#qdMuyuWood)" />
      <!-- 底部暗缘与立体感 -->
      <path d="M11 62c2 17 19 28 41 28s39-11 41-28c-8 11-22 18-41 18S19 73 11 62Z" fill="#4d2a12" opacity=".48" />
      <!-- 顶部柔光 -->
      <path d="M22 40c8-9 21-13 34-12" stroke="#f6d5a8" stroke-width="3.6" stroke-linecap="round" fill="none" opacity=".52" />
      <!-- 鱼鳞雕纹 -->
      <g stroke="#6b3b1a" stroke-width="1.15" fill="none" opacity=".5" stroke-linecap="round">
        <path d="M42 34q5 5 10 0M52 32q5 5 10 0M62 34q5 5 9 1" />
        <path d="M37 40q5 5 10 0M47 38q5 5 10 0M57 38q5 5 10 0M67 40q4 4 8 1" />
        <path d="M42 46q5 5 10 0M52 45q5 5 10 0M62 46q4 4 8 1" />
      </g>
      <!-- 鱼头与卷尾浮雕 -->
      <path d="M24 47c4-5 9-7 14-6" stroke="#6b3b1a" stroke-width="1.4" fill="none" opacity=".55" stroke-linecap="round" />
      <circle cx="30" cy="43" r="2.1" fill="#542d13" opacity=".75" />
      <path d="M72 30c7-6 15-3 14 4-1 6-9 8-12 3-2-4 2-7 5-5" stroke="#643617" stroke-width="1.6" fill="none" opacity=".65" stroke-linecap="round" />
      <!-- 狭长鱼嘴开口 -->
      <path d="M17 62Q49 77 87 57Q53 71 18 59Z" fill="url(#qdMuyuSlit)" />
      <path d="M19 60Q52 72 85 56" stroke="#dfa86c" stroke-width="1.2" fill="none" opacity=".55" stroke-linecap="round" />
    </g>

    <!-- 木槌（敲击时绕柄尾摆动） -->
    <g class="muyu-mallet">
      <path d="M99 34L109 84" stroke="url(#qdMuyuStick)" stroke-width="5.4" stroke-linecap="round" />
      <path d="M99 36L106 74" stroke="#e2b17b" stroke-width="1.2" stroke-linecap="round" opacity=".45" />
      <ellipse cx="96" cy="29" rx="9.5" ry="8.2" fill="url(#qdMuyuWood)" stroke="#693b1a" stroke-width="1" />
      <ellipse cx="93" cy="26" rx="3.4" ry="2.2" fill="#f5d3a6" opacity=".55" transform="rotate(-25 93 26)" />
    </g>
  </svg>
</template>

<style scoped>
.muyu-art { width: 100%; height: 100%; display: block; overflow: visible; }
.muyu-fish { transform-box: view-box; transform-origin: 52px 66px; }
.muyu-mallet { transform-box: view-box; transform-origin: 107px 82px; }
.muyu-art.hit .muyu-fish { animation: qdMuyuFish .34s cubic-bezier(.24, 1.4, .48, 1); }
.muyu-art.hit .muyu-mallet { animation: qdMuyuMallet .34s cubic-bezier(.24, 1.26, .5, 1); }
@keyframes qdMuyuFish {
  0% { transform: scale(1, 1) translateY(0); }
  18% { transform: scale(1.06, .93) translateY(2px); }
  46% { transform: scale(.97, 1.03) translateY(-1px); }
  72% { transform: scale(1.015, .99) translateY(0); }
  100% { transform: scale(1, 1) translateY(0); }
}
@keyframes qdMuyuMallet {
  0% { transform: rotate(0deg); }
  20% { transform: rotate(-20deg); }
  44% { transform: rotate(-4deg); }
  72% { transform: rotate(-9deg); }
  100% { transform: rotate(0deg); }
}
</style>
