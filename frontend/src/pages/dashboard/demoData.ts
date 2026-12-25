// demoData.ts — 总览新手感小组件的内置演示数据（由 docs/local/ 的交互 Demo 导出）
// 换算器单位表、每日一言 / 今日诗词语料、2026–2028 假期表、三站热榜、网址导航默认网址。
// 这些内容目前没有对应后端接口，先在本地使用；接入真实接口时只需替换数据源，卡片结构不变。

export interface ConvUnit { n: string; sym: string; f?: number }
export interface ConvCat { labelKey: string; temp?: boolean; units: Record<string, ConvUnit> }
export interface QuoteItem { t: string; f: string }
export interface PoemItem { title: string; author: string; lines: string[] }
export interface HolidayItem { nameKey: string; start: string; end: string }
export interface LpItem { id: string; name: string; url: string; letter: string; cls: string; group: string }
export type HotSourceId = 'douyin' | 'zhihu' | 'baidu'

export const CONV_CATS: Record<string, ConvCat> = {
  "length": {
    "labelKey": "dashwConvLength",
    "temp": false,
    "units": {
      "m": {
        "n": "米",
        "sym": "m",
        "f": 1
      },
      "km": {
        "n": "千米",
        "sym": "km",
        "f": 1000
      },
      "cm": {
        "n": "厘米",
        "sym": "cm",
        "f": 0.01
      },
      "mm": {
        "n": "毫米",
        "sym": "mm",
        "f": 0.001
      },
      "li": {
        "n": "里",
        "sym": "里",
        "f": 500
      },
      "mile": {
        "n": "英里",
        "sym": "mi",
        "f": 1609.344
      },
      "ft": {
        "n": "英尺",
        "sym": "ft",
        "f": 0.3048
      },
      "inch": {
        "n": "英寸",
        "sym": "in",
        "f": 0.0254
      }
    }
  },
  "weight": {
    "labelKey": "dashwConvWeight",
    "temp": false,
    "units": {
      "kg": {
        "n": "千克",
        "sym": "kg",
        "f": 1
      },
      "g": {
        "n": "克",
        "sym": "g",
        "f": 0.001
      },
      "jin": {
        "n": "斤",
        "sym": "斤",
        "f": 0.5
      },
      "t": {
        "n": "吨",
        "sym": "t",
        "f": 1000
      },
      "lb": {
        "n": "磅",
        "sym": "lb",
        "f": 0.45359237
      },
      "oz": {
        "n": "盎司",
        "sym": "oz",
        "f": 0.0283495
      }
    }
  },
  "temp": {
    "labelKey": "dashwConvTemp",
    "temp": true,
    "units": {
      "c": {
        "n": "℃",
        "sym": "℃"
      },
      "f": {
        "n": "℉",
        "sym": "℉"
      },
      "k": {
        "n": "K",
        "sym": "K"
      }
    }
  },
  "data": {
    "labelKey": "dashwConvData",
    "temp": false,
    "units": {
      "B": {
        "n": "B",
        "sym": "B",
        "f": 1
      },
      "KB": {
        "n": "KB",
        "sym": "KB",
        "f": 1024
      },
      "MB": {
        "n": "MB",
        "sym": "MB",
        "f": 1048576
      },
      "GB": {
        "n": "GB",
        "sym": "GB",
        "f": 1073741824
      },
      "TB": {
        "n": "TB",
        "sym": "TB",
        "f": 1099511627776
      }
    }
  }
};

export const QUOTE_LIST: QuoteItem[] = [
  {
    "t": "把注意力放在能改变的事上，其余的交给时间。",
    "f": "罗曼·罗兰"
  },
  {
    "t": "慢慢来，比较快。",
    "f": "佚名"
  },
  {
    "t": "种一棵树最好的时间是十年前，其次是现在。",
    "f": "丹比萨·莫约"
  },
  {
    "t": "所谓成长，就是不断发现自己以前是个傻瓜的过程。",
    "f": "佚名"
  },
  {
    "t": "人的一切痛苦，本质上都是对自己无能的愤怒。",
    "f": "王小波"
  },
  {
    "t": "生活不是等待风暴过去，而是学会在雨中跳舞。",
    "f": "维维安·格林"
  },
  {
    "t": "凡心所向，素履以往；生如逆旅，一苇以航。",
    "f": "七堇年"
  },
  {
    "t": "你现在的气质里，藏着你走过的路、读过的书和爱过的人。",
    "f": "佚名"
  },
  {
    "t": "把每一天当作礼物，而不是理所当然。",
    "f": "佚名"
  },
  {
    "t": "不必匆忙，不必火花四溅，不必成为别人，只需做自己。",
    "f": "伍尔夫"
  }
];

export const POEM_LIST: PoemItem[] = [
  {
    "title": "静夜思",
    "author": "李白 · 唐",
    "lines": [
      "床前明月光，疑是地上霜。",
      "举头望明月，低头思故乡。"
    ]
  },
  {
    "title": "登鹳雀楼",
    "author": "王之涣 · 唐",
    "lines": [
      "白日依山尽，黄河入海流。",
      "欲穷千里目，更上一层楼。"
    ]
  },
  {
    "title": "春晓",
    "author": "孟浩然 · 唐",
    "lines": [
      "春眠不觉晓，处处闻啼鸟。",
      "夜来风雨声，花落知多少。"
    ]
  },
  {
    "title": "江雪",
    "author": "柳宗元 · 唐",
    "lines": [
      "千山鸟飞绝，万径人踪灭。",
      "孤舟蓑笠翁，独钓寒江雪。"
    ]
  },
  {
    "title": "相思",
    "author": "王维 · 唐",
    "lines": [
      "红豆生南国，春来发几枝。",
      "愿君多采撷，此物最相思。"
    ]
  },
  {
    "title": "山行",
    "author": "杜牧 · 唐",
    "lines": [
      "远上寒山石径斜，白云生处有人家。",
      "停车坐爱枫林晚，霜叶红于二月花。"
    ]
  },
  {
    "title": "水调歌头（节选）",
    "author": "苏轼 · 宋",
    "lines": [
      "人有悲欢离合，月有阴晴圆缺，此事古难全。",
      "但愿人长久，千里共婵娟。"
    ]
  },
  {
    "title": "竹石",
    "author": "郑燮 · 清",
    "lines": [
      "咬定青山不放松，立根原在破岩中。",
      "千磨万击还坚劲，任尔东西南北风。"
    ]
  }
];

export const HOLIDAYS: HolidayItem[] = [
  {
    "nameKey": "dashwHolidayNewYear",
    "start": "2026-01-01",
    "end": "2026-01-03"
  },
  {
    "nameKey": "dashwHolidaySpring",
    "start": "2026-02-17",
    "end": "2026-02-23"
  },
  {
    "nameKey": "dashwHolidayQingming",
    "start": "2026-04-04",
    "end": "2026-04-06"
  },
  {
    "nameKey": "dashwHolidayLabor",
    "start": "2026-05-01",
    "end": "2026-05-05"
  },
  {
    "nameKey": "dashwHolidayDragon",
    "start": "2026-06-19",
    "end": "2026-06-21"
  },
  {
    "nameKey": "dashwHolidayMidAutumn",
    "start": "2026-09-25",
    "end": "2026-09-27"
  },
  {
    "nameKey": "dashwHolidayNational",
    "start": "2026-10-01",
    "end": "2026-10-07"
  },
  {
    "nameKey": "dashwHolidayNewYear",
    "start": "2027-01-01",
    "end": "2027-01-03"
  },
  {
    "nameKey": "dashwHolidaySpring",
    "start": "2027-02-06",
    "end": "2027-02-12"
  },
  {
    "nameKey": "dashwHolidayQingming",
    "start": "2027-04-04",
    "end": "2027-04-06"
  },
  {
    "nameKey": "dashwHolidayLabor",
    "start": "2027-05-01",
    "end": "2027-05-05"
  },
  {
    "nameKey": "dashwHolidayDragon",
    "start": "2027-06-09",
    "end": "2027-06-11"
  },
  {
    "nameKey": "dashwHolidayMidAutumn",
    "start": "2027-09-15",
    "end": "2027-09-17"
  },
  {
    "nameKey": "dashwHolidayNational",
    "start": "2027-10-01",
    "end": "2027-10-07"
  },
  {
    "nameKey": "dashwHolidayNewYear",
    "start": "2028-01-01",
    "end": "2028-01-03"
  },
  {
    "nameKey": "dashwHolidaySpring",
    "start": "2028-01-26",
    "end": "2028-02-01"
  },
  {
    "nameKey": "dashwHolidayQingming",
    "start": "2028-04-04",
    "end": "2028-04-06"
  },
  {
    "nameKey": "dashwHolidayLabor",
    "start": "2028-05-01",
    "end": "2028-05-05"
  },
  {
    "nameKey": "dashwHolidayDragon",
    "start": "2028-05-28",
    "end": "2028-05-30"
  },
  {
    "nameKey": "dashwHolidayMidAutumn",
    "start": "2028-10-03",
    "end": "2028-10-05"
  },
  {
    "nameKey": "dashwHolidayNational",
    "start": "2028-10-01",
    "end": "2028-10-07"
  }
];

export const HOT_DATA: Record<HotSourceId, string[][][]> = {
  "douyin": [
    [
      [
        "寒潮蓝色预警继续发布，多地气温将创新低",
        "412.6万"
      ],
      [
        "年末复盘怎么写才不像流水账",
        "286.3万"
      ],
      [
        "今年你读完了哪几本书",
        "164.8万"
      ],
      [
        "新款折叠屏手机发布会定档",
        "152.1万"
      ],
      [
        "打工人午休到底该不该睡满一小时",
        "118.4万"
      ],
      [
        "这届年轻人的存钱新方式",
        "97.2万"
      ],
      [
        "城市里最适合散步的几条路线",
        "84.6万"
      ],
      [
        "冬天第一顿火锅吃什么",
        "76.9万"
      ],
      [
        "把旧手机改造成桌面时钟",
        "65.3万"
      ]
    ],
    [
      [
        "今天你那里的日落是什么颜色",
        "398.2万"
      ],
      [
        "通勤路上最适合听的播客",
        "271.4万"
      ],
      [
        "年底冲刺计划立起来了吗",
        "198.5万"
      ],
      [
        "程序员最想要的圣诞礼物",
        "143.7万"
      ],
      [
        "如何用一张表管理一整年",
        "121.6万"
      ],
      [
        "周末宅家做饭指南",
        "96.8万"
      ],
      [
        "被猫打翻的键盘长什么样",
        "83.1万"
      ],
      [
        "今年最值的一笔开销",
        "74.5万"
      ],
      [
        "早起一小时能多做什么",
        "62.4万"
      ]
    ]
  ],
  "zhihu": [
    [
      [
        "有什么事是你工作后才明白的？",
        "1286 万热度"
      ],
      [
        "如何评价一款真正好用的效率软件？",
        "842 万热度"
      ],
      [
        "为什么冬天起床特别难？",
        "653 万热度"
      ],
      [
        "普通人如何系统地提升表达能力？",
        "521 万热度"
      ],
      [
        "你有哪些坚持了三年的小习惯？",
        "418 万热度"
      ],
      [
        "怎样把一间小房间布置得舒服？",
        "376 万热度"
      ],
      [
        "有哪些相见恨晚的厨房小技巧？",
        "309 万热度"
      ],
      [
        "一个人住要准备哪些必需品？",
        "264 万热度"
      ],
      [
        "长期跑步会给身体带来什么变化？",
        "198 万热度"
      ]
    ],
    [
      [
        "怎样在一年里读完二十本书？",
        "1152 万热度"
      ],
      [
        "为什么有些人越忙越有松弛感？",
        "768 万热度"
      ],
      [
        "有哪些便宜又实用的桌面好物？",
        "604 万热度"
      ],
      [
        "如何写出让人愿意读的周报？",
        "497 万热度"
      ],
      [
        "旅行的意义到底是什么？",
        "431 万热度"
      ],
      [
        "零基础怎么开始学做菜？",
        "385 万热度"
      ],
      [
        "有哪些值得一直看的纪录片？",
        "312 万热度"
      ],
      [
        "该怎么给自己的生活做减法？",
        "247 万热度"
      ],
      [
        "熬夜之后如何快速恢复状态？",
        "183 万热度"
      ]
    ]
  ],
  "baidu": [
    [
      [
        "全国多地迎来大降温",
        "498.6万"
      ],
      [
        "年终奖计算方式",
        "396.1万"
      ],
      [
        "冬季养生小常识",
        "285.7万"
      ],
      [
        "2027 年放假安排",
        "243.8万"
      ],
      [
        "新款笔记本电脑对比",
        "187.2万"
      ],
      [
        "春运购票时间表",
        "156.4万"
      ],
      [
        "家常菜做法大全",
        "122.9万"
      ],
      [
        "城市公园免费开放",
        "98.6万"
      ],
      [
        "手机清理内存技巧",
        "75.3万"
      ]
    ],
    [
      [
        "元旦假期出行提醒",
        "512.4万"
      ],
      [
        "这个冬天怎么穿不臃肿",
        "367.5万"
      ],
      [
        "高铁新增班次查询",
        "279.1万"
      ],
      [
        "高效整理桌面的方法",
        "211.6万"
      ],
      [
        "年末换手机怎么选",
        "173.8万"
      ],
      [
        "各地跨年活动清单",
        "142.2万"
      ],
      [
        "居家运动十分钟",
        "109.7万"
      ],
      [
        "年度好剧推荐",
        "88.4万"
      ],
      [
        "咖啡和茶的提神差别",
        "69.5万"
      ]
    ]
  ]
};

export const LP_GROUPS: [string, string][] = [
  [
    "common",
    "dashwLpCommon"
  ],
  [
    "dev",
    "dashwLpDev"
  ],
  [
    "design",
    "dashwLpDesign"
  ]
];

export const LP_FILTERS: [string, string][] = [['all', 'dashwLpAll'], ...LP_GROUPS];

export const LP_ITEMS: LpItem[] = [
  {
    "id": "lp1",
    "name": "GitHub",
    "url": "https://github.com",
    "letter": "G",
    "cls": "g1",
    "group": "common"
  },
  {
    "id": "lp2",
    "name": "掘金",
    "url": "https://juejin.cn",
    "letter": "掘",
    "cls": "g2",
    "group": "common"
  },
  {
    "id": "lp3",
    "name": "知乎",
    "url": "https://zhihu.com",
    "letter": "知",
    "cls": "g3",
    "group": "common"
  },
  {
    "id": "lp4",
    "name": "B站",
    "url": "https://bilibili.com",
    "letter": "B",
    "cls": "g4",
    "group": "common"
  },
  {
    "id": "lp5",
    "name": "少数派",
    "url": "https://sspai.com",
    "letter": "少",
    "cls": "g5",
    "group": "common"
  },
  {
    "id": "lp6",
    "name": "V2EX",
    "url": "https://v2ex.com",
    "letter": "V",
    "cls": "g6",
    "group": "common"
  },
  {
    "id": "lp7",
    "name": "文档",
    "url": "https://docs.qq.com",
    "letter": "文",
    "cls": "g7",
    "group": "common"
  },
  {
    "id": "lp8",
    "name": "知识库",
    "url": "https://kb.example.com",
    "letter": "知",
    "cls": "g8",
    "group": "common"
  },
  {
    "id": "lp9",
    "name": "豆瓣",
    "url": "https://douban.com",
    "letter": "豆",
    "cls": "g6",
    "group": "common"
  },
  {
    "id": "lp10",
    "name": "微博",
    "url": "https://weibo.com",
    "letter": "微",
    "cls": "g5",
    "group": "common"
  },
  {
    "id": "lp11",
    "name": "邮箱",
    "url": "https://mail.example.com",
    "letter": "邮",
    "cls": "g1",
    "group": "common"
  },
  {
    "id": "lp12",
    "name": "图床",
    "url": "https://img.example.com",
    "letter": "图",
    "cls": "g3",
    "group": "common"
  },
  {
    "id": "lp13",
    "name": "网盘",
    "url": "https://pan.example.com",
    "letter": "网",
    "cls": "g2",
    "group": "common"
  },
  {
    "id": "lp14",
    "name": "剪贴板",
    "url": "https://clipboard.example.com",
    "letter": "剪",
    "cls": "g3",
    "group": "common"
  },
  {
    "id": "lp15",
    "name": "翻译",
    "url": "https://translate.example.com",
    "letter": "翻",
    "cls": "g4",
    "group": "common"
  },
  {
    "id": "lp16",
    "name": "快递",
    "url": "https://express.example.com",
    "letter": "快",
    "cls": "g6",
    "group": "common"
  },
  {
    "id": "lp17",
    "name": "听歌",
    "url": "https://music.example.com",
    "letter": "听",
    "cls": "g7",
    "group": "common"
  },
  {
    "id": "lp18",
    "name": "地图",
    "url": "https://map.example.com",
    "letter": "地",
    "cls": "g8",
    "group": "common"
  },
  {
    "id": "lp19",
    "name": "淘宝",
    "url": "https://taobao.com",
    "letter": "淘",
    "cls": "g5",
    "group": "common"
  },
  {
    "id": "lp20",
    "name": "京东",
    "url": "https://jd.com",
    "letter": "京",
    "cls": "g1",
    "group": "common"
  },
  {
    "id": "lp21",
    "name": "百度",
    "url": "https://baidu.com",
    "letter": "百",
    "cls": "g3",
    "group": "common"
  },
  {
    "id": "lp22",
    "name": "必应",
    "url": "https://bing.com",
    "letter": "必",
    "cls": "g4",
    "group": "common"
  },
  {
    "id": "lp23",
    "name": "语雀",
    "url": "https://yuque.com",
    "letter": "语",
    "cls": "g7",
    "group": "common"
  },
  {
    "id": "lp24",
    "name": "飞书",
    "url": "https://feishu.cn",
    "letter": "飞",
    "cls": "g8",
    "group": "common"
  },
  {
    "id": "lp25",
    "name": "MDN",
    "url": "https://developer.mozilla.org",
    "letter": "M",
    "cls": "g3",
    "group": "dev"
  },
  {
    "id": "lp26",
    "name": "Stack",
    "url": "https://stackoverflow.com",
    "letter": "S",
    "cls": "g6",
    "group": "dev"
  },
  {
    "id": "lp27",
    "name": "React",
    "url": "https://react.dev",
    "letter": "R",
    "cls": "g2",
    "group": "dev"
  },
  {
    "id": "lp28",
    "name": "Go",
    "url": "https://go.dev",
    "letter": "G",
    "cls": "g1",
    "group": "dev"
  },
  {
    "id": "lp29",
    "name": "Figma",
    "url": "https://figma.com",
    "letter": "F",
    "cls": "g4",
    "group": "dev"
  },
  {
    "id": "lp30",
    "name": "Jenkins",
    "url": "https://jenkins.example.com",
    "letter": "J",
    "cls": "g7",
    "group": "dev"
  },
  {
    "id": "lp31",
    "name": "CI",
    "url": "https://ci.example.com",
    "letter": "C",
    "cls": "g5",
    "group": "dev"
  },
  {
    "id": "lp32",
    "name": "Docker",
    "url": "https://hub.docker.com",
    "letter": "D",
    "cls": "g8",
    "group": "dev"
  },
  {
    "id": "lp33",
    "name": "PyPI",
    "url": "https://pypi.org",
    "letter": "P",
    "cls": "g3",
    "group": "dev"
  },
  {
    "id": "lp34",
    "name": "Rust",
    "url": "https://rust-lang.org",
    "letter": "R",
    "cls": "g5",
    "group": "dev"
  },
  {
    "id": "lp35",
    "name": "Nginx",
    "url": "https://nginx.org",
    "letter": "N",
    "cls": "g6",
    "group": "dev"
  },
  {
    "id": "lp36",
    "name": "Grafana",
    "url": "https://grafana.example.com",
    "letter": "G",
    "cls": "g7",
    "group": "dev"
  },
  {
    "id": "lp37",
    "name": "Dribbble",
    "url": "https://dribbble.com",
    "letter": "D",
    "cls": "g4",
    "group": "design"
  },
  {
    "id": "lp38",
    "name": "Behance",
    "url": "https://behance.net",
    "letter": "B",
    "cls": "g2",
    "group": "design"
  },
  {
    "id": "lp39",
    "name": "站酷",
    "url": "https://zcool.com.cn",
    "letter": "站",
    "cls": "g5",
    "group": "design"
  },
  {
    "id": "lp40",
    "name": "花瓣",
    "url": "https://huaban.com",
    "letter": "花",
    "cls": "g4",
    "group": "design"
  },
  {
    "id": "lp41",
    "name": "Unsplash",
    "url": "https://unsplash.com",
    "letter": "U",
    "cls": "g1",
    "group": "design"
  },
  {
    "id": "lp42",
    "name": "IconPark",
    "url": "https://iconpark.oceanengine.com",
    "letter": "I",
    "cls": "g3",
    "group": "design"
  },
  {
    "id": "lp43",
    "name": "Lucide",
    "url": "https://lucide.dev",
    "letter": "L",
    "cls": "g6",
    "group": "design"
  },
  {
    "id": "lp44",
    "name": "色值表",
    "url": "https://colorhunt.co",
    "letter": "色",
    "cls": "g7",
    "group": "design"
  }
];
