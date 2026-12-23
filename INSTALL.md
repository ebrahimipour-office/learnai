# راهنمای نصب Learning Hub

Learning Hub یک فایل اجرایی تنهاست (`hub.exe` برای ویندوز، `hub` برای لینوکس، `hub-macos-arm64` برای مک با تراشه Apple و `hub-macos-amd64` برای مک اینتل). نسخه‌های مک ساخته می‌شوند ولی **هنوز روی مک آزموده نشده‌اند**. قالب‌ها، مهارت‌ها و مهاجرت‌های پایگاه داده درون همین فایل‌اند و به نصب چیز دیگری جز ابزار AI نیاز ندارد.

## پیش‌نیاز: ابزار AI

دست‌کم **یکی** از سه ابزار زیر باید روی سیستم نصب، در `PATH` و وارد حساب باشد. Learning Hub خودش چیزی نصب یا وارد نمی‌کند؛ فقط ابزار را در حالت بدون رابط (headless) اجرا می‌کند. `hub doctor` ابزارِ `[adapter] kind` را می‌سنجد (نسخه، ورود، پشتیبانی از `stream-json` و `--json-schema`).

### Antigravity (`agy`) — پیش‌فرض

1. `agy` را نصب کنید و `agy --version` اجرا شود (آزموده با 1.5.4).
2. یک‌بار `agy` را باز کنید و `/login` بزنید. `agy models` باید فهرست مدل‌ها را چاپ کند؛ در غیر این صورت کارها با «نیاز به ورود» متوقف می‌شوند.
3. مدل پیش‌فرض، مدل خود agy است (`model = ""`)؛ برای مدل دیگر یکی از شناسه‌های `agy models` را در `[adapter] model` بگذارید.
4. برنامه `agy` را این‌گونه اجرا می‌کند:

   ```
   agy --dangerously-skip-permissions -p <prompt> --output-format stream-json --json-schema <work>/output.schema.json [--model <model>] [--effort <effort>] --print-timeout <t> --sandbox
   ```

   - `--dangerously-skip-permissions` با `[adapter] skip_permissions` (پیش‌فرض `true`) می‌آید؛ بدون آن `agy` در حالت headless هر درخواست مجوز (مثلاً `read_file`) را رد می‌کند و نوبت **بدون خروجی** تمام می‌شود.
   - این پرچم فقط همراه `--sandbox` مجاز است: `skip_permissions = true` با `sandbox = false` ⇐ برنامه اجرا نمی‌شود. گذاشتن این پرچم در `extra_args` هم رد می‌شود.
   - **ریسک:** با این پرچم مدل می‌تواند بیرون از پوشه کار هم بخواند/بنویسد. دایرکتوری پایه را داخل مخزن کد یا پوشه حساس نگذارید. اگر نمی‌خواهید، `skip_permissions = false` بگذارید (احتمال خروجی خالی بالا می‌رود).

### Claude Code (`claude`)

1. Claude Code را نصب کنید و `claude --version` اجرا شود؛ نسخه باید `--json-schema` و `--output-format stream-json` را در `claude --help` داشته باشد.
2. یک‌بار `claude` را باز کنید و وارد شوید؛ `claude auth status` باید `loggedIn: true` بدهد.
3. برنامه آن را با `-p … --tools Read,Glob,Grep --allowedTools Read(./**),Glob(./**),Grep(./**) --no-session-persistence --strict-mcp-config --setting-sources ""` اجرا می‌کند: فقط خواندن درون پوشه کاری (`WorkDir`)، بدون دسترسی به فایل‌های خارج از آن (نظیر `app.db` یا کلیدهای سیستم)، بدون MCP، هوک و بدون بارگذاری تنظیمات پروژه (`.claude/settings.json`) یا کاربر. نیازی به تنظیم مجوز یا `--dangerously-skip-permissions` نیست (و در `extra_args` ممنوع است).
4. **توارث متغیرهای محیطی (CR-I9):** پردازه‌های فرزند ابزار AI کل متغیرهای محیطی شل اجراکننده `hub` را به ارث می‌برند (که برای توکن‌های احراز هویت و دسترسی ضروری است). متغیرهایی نظیر `ANTHROPIC_API_KEY` یا `CLAUDECODE` در شل جاری، رفتار Claude Code را مستقیماً تحت تأثیر قرار می‌دهند.

### Codex (`codex`)

1. Codex CLI را نصب کنید و `codex --version` اجرا شود؛ `codex exec --help` باید `--json` داشته باشد.
2. `codex login` را اجرا کنید؛ `codex login status` باید موفق باشد.
3. برنامه آن را با `codex exec --json --skip-git-repo-check --sandbox read-only …` اجرا می‌کند؛ پرچم‌های `--sandbox`، `--yolo`، `--full-auto` و `--dangerously-bypass-approvals-and-sandbox` در `extra_args` ممنوع‌اند.

> [!WARNING]
> **ریسک امنیتی دسترسی خواندن Codex:** ساندباکس `read-only` در Codex امکان خواندن تمام دیسک را به فرآیند می‌دهد و ابزار پرچمی برای محدودسازی مسیر خواندن به پوشه کاری ندارد. در صورت وجود تزریق پرامپت خصمانه درون منابع نقشه راه، امکان دارد ابزار فایل‌های دیگر را بخواند و محتوای آن‌ها در خروجی منعکس شود. توصیه می‌شود در محیط‌های با فایل‌های حساس، از `antigravity` یا `claude` که ایزولاسیون دقیق‌تری دارند استفاده کنید.

## نصب

1. یک پوشه برای داده‌های یادگیری بسازید؛ مثلاً `C:\Users\<شما>\LearningHub`. این «دایرکتوری پایه» است و همه درس‌ها، تمرین‌ها، پاسخ‌ها و گزارش‌ها در آن ذخیره می‌شوند. آن را **داخل پوشه همگام‌شده ابری** (OneDrive، Dropbox) نگذارید.
2. `hub.exe` را در همین پوشه یا هر جای دیگر کپی کنید.
3. در ترمینال، داخل دایرکتوری پایه، سلامت محیط را بسنجید:

   ```
   hub.exe doctor
   ```

   خروجی باید با `[OK] ready` تمام شود. در غیر این صورت پیام آن مشخص می‌کند چه چیزی کم است.

## اجرا

داخل دایرکتوری پایه:

```
hub.exe serve
```

برنامه پس از گرفتن پورت یک خط ساده با نشانی در خروجی چاپ می‌کند (`LearningHub is running at http://127.0.0.1:8787`)؛ لاگ‌های JSON به stderr می‌روند. مرورگر را روی همین نشانی باز کنید، یا با `hub.exe serve --open` بگذارید برنامه خودش مرورگر پیش‌فرض را باز کند (اگر نشد فقط یادداشتی چاپ می‌شود و سرور کار می‌کند). اگر پورت در اختیار برنامه دیگری باشد، برنامه با کد ۱ و پیامی که پورت را نام می‌برد خارج می‌شود؛ برنامه دیگر را ببندید یا پورت دیگری در کلید `listen` در `config.toml` بگذارید. در اولین اجرا صفحه تنظیمات باز می‌شود؛ پس از خواندن متن حریم خصوصی (محتوا و پاسخ‌ها برای ابزار AI فرستاده می‌شوند) آن را تأیید کنید.

- **محل و بارگذاری تنظیمات:**
  - بدون `--config`، برنامه فایل `config.toml` را به این ترتیب جست‌وجو و اولین فایل موجود را بارگذاری می‌کند: (۱) پوشه جاری (`cwd`)؛ (۲) پوشه داده سیستم‌عامل که در بند بعد آمده است (اگر پوشه جاری `app.db` داشته باشد، این گام رد می‌شود)؛ (۳) `%APPDATA%\LearningHub\config.toml` در ویندوز، یا `$XDG_CONFIG_HOME/learninghub/config.toml` یا `~/.config/learninghub/config.toml` در لینوکس و مک. اگر هیچ‌کدام نبود، تنظیمات پیش‌فرض داخلی را اعمال می‌کند. یک نمونه مستند در `config.example.toml` قرار دارد.
  - **محل داده‌ها (`base_dir`):** اگر در config تعیین نشده باشد، پوشه داده سیستم‌عامل است: `%LOCALAPPDATA%\LearningHub` (ویندوز)، `~/.local/share/learninghub` یا `$XDG_DATA_HOME/learninghub` (لینوکس)، `~/Library/Application Support/LearningHub` (مک) — مستقل از پوشه‌ای که برنامه از آن اجرا می‌شود. فقط برای سازگاری با نصب‌های قدیمی، اگر پوشه جاری از قبل `app.db` یا `config.toml` داشته باشد همان استفاده می‌شود (با هشدار). `hub doctor` و صفحه تنظیمات مسیر پوشه و `app.db` را نشان می‌دهند. پوشه کد منبع یا `dist/` را `base_dir` نکنید (`make clean` پاکش می‌کند و `AGENTS.md` مخزن به پرامپت‌ها می‌رود).
  - **انتقال داده موجود:** برنامه را ببندید، `app.db*`، `topics/`، `roadmaps/`، `.app/`، `profile.md` و `.agent/` را به پوشه جدید منتقل کنید — یا به‌جای انتقال، `base_dir` را در config روی پوشه فعلی ثابت کنید.
  - با پرچم اختیاری `--config <مسیر>\config.toml` می‌توانید یک فایل تنظیمات دلخواه را معرفی کنید تا مستقل از مسیرهای بالا اعمال شود.
  - در فایل `config.toml` می‌توانید `base_dir`، مدل (`[adapter] model`) و ویرایشگر (`[editor] command`) را تعیین کنید. اگر Jobها با «ابزار AI مدتی پاسخ نداد» شکست خوردند، `[jobs] stall_timeout` (پیش‌فرض `"6m"`) را افزایش دهید.
- **قوانین و بازه‌های معتبر تنظیمات (`config.toml`):**
  - **زمان‌ها و مهلت‌ها:** تمام فیلدهای مدت‌زمان (`draft_ttl` و فیلدهای بخش `[jobs]` شامل `timeout_lesson`, `timeout_exercises`, `timeout_evaluate_item`, `timeout_evaluate`, `timeout_analyze`, `stall_timeout`) باید همراه با پسوند واحد زمانی (مانند `"10m"`، `"30s"` یا `"1h"`) درج شوند و حداقل برابر با ۱ ثانیه (`>= 1s`) باشند. درج اعداد صحیح بدون واحد به عنوان نانوثانیه تفسیر شده و مقادیر زیر ۱ ثانیه، صفر یا منفی بلافاصله با خطای اعتبارسنجی رد می‌شوند.
  - **دوره نگهداری لاگ‌ها:** مقدار `log_retention_days` باید حداقل ۱ روز (`>= 1`) باشد (پیش‌فرض ۳۰ روز).
  - **کلیدهای ناشناخته و فایل‌های ناموجود:** وجود هرگونه کلید ناشناخته یا غلط املایی در `config.toml`، یا مشخص کردن فایلی در `--config` که وجود ندارد، مانع بالا آمدن سرور شده و با خطای شفاف برنامه را متوقف می‌کند.
- **انتخاب ابزار AI:** در صفحه «تنظیمات» بین `antigravity` (agy)، `claude` (Claude Code) و `codex` یکی را انتخاب کنید؛ انتخاب در پایگاه داده ذخیره می‌شود و فقط وقتی هیچ کاری در صف یا در حال اجرا نیست قابل تغییر است. ابزار پیش‌فرض قبل از انتخاب: `[adapter] kind`. هر ابزار باید طبق بخش «پیش‌نیاز» نصب و وارد شده باشد. تنظیمات `agy` کلیدهای بالای `[adapter]` است؛ مدل و مسیر Claude و Codex جداگانه تنظیم می‌شود (خالی = پیش‌فرض خود ابزار):

  ```toml
  [adapter]
  kind             = "antigravity"   # antigravity | claude | codex
  binary           = "agy"
  model            = ""              # خالی = مدل خود agy؛ یا یکی از `agy models`
  effort           = ""              # خالی، یا low | medium | high | xhigh | max
  sandbox          = true
  skip_permissions = true            # فقط agy؛ نیازمند sandbox = true
  extra_args       = []

  [adapter.claude]
  binary = "claude"
  model  = "sonnet"
  effort = "medium"

  [adapter.codex]
  binary = "codex"
  model  = ""
  ```
- **مهارت‌ها:** اولین اجرا `AGENTS.md`، `profile.md` و مهارت‌ها را در `.agent/<نام>/SKILL.md` دایرکتوری پایه می‌سازد. وقتی نسخه جدیدتری از یک مهارت درون برنامه باشد، صفحه تنظیمات «نسخه جدید مهارت» را نشان می‌دهد؛ ارتقا فقط با دکمه انجام می‌شود و از نسخه قبلی پشتیبان (`SKILL.<نسخه>.bak.md`) می‌ماند.
- **ورود Roadmap:** پس از آپلود، تشخیص سرفصل‌ها با AI خودکار اجرا می‌شود و پیشنهاد درختی (هر سرفصل یک رکورد، والد/فرزند) اعمال می‌شود. تأیید تا رسیدن پیشنهاد غیرفعال است؛ اگر AI در دسترس نبود، «ادامه بدون AI» همه سرفصل‌ها را رکورد می‌کند.
- سرور فقط روی `127.0.0.1` گوش می‌دهد و از شبکه بیرونی در دسترس نیست. در هر لحظه فقط یک نمونه اجرا می‌شود.

## فرمان‌ها

| فرمان | کار |
|---|---|
| `hub serve [--open]` | اجرای برنامه (پیش‌فرض)؛ `--open` مرورگر را باز می‌کند |
| `hub doctor [--json] [--live]` | بررسی ابزار AI و نوشتنی‌بودن دایرکتوری پایه؛ `--live` یک درخواست واقعی کوچک `{"answer":"pong"}` می‌فرستد (توکن مصرف می‌کند) و زمان، توکن یا خطای طبقه‌بندی‌شده و مسیر لاگ خام را چاپ می‌کند |
| `hub migrate` | ساخت/به‌روزرسانی پایگاه داده `app.db` |
| `hub backup [--out file.zip]` | پشتیبان کامل در یک ZIP (برنامه باید بسته باشد)؛ بدون `--out` فایل `learninghub-<تاریخ>.zip` در پوشه جاری ساخته می‌شود |
| `hub restore --from file.zip --to folder` | باز کردن پشتیبان در یک پوشه تازه یا خالی (بخش «Restoring a full backup») |
| `hub rebuild [--db path]` | بازسازی پایگاه داده از روی فایل‌ها روی DB خالی (فایل‌ها فقط خوانده می‌شوند) |
| `hub version` | نسخه |

## پشتیبان و بازیابی

- برنامه روزانه نسخه پشتیبان `app.db` را در `.app/backup/` می‌سازد (۷ نسخه آخر).
- فایل‌های زیر `topics/` و `roadmaps/` منبع اصلی‌اند؛ با از دست رفتن `app.db` می‌توانید با `hub rebuild` آن را دوباره بسازید.

## بازیابی در صورت توقف ناگهانی یا کرش (Crash Recovery & Troubleshooting)

اگر سرور یا سیستم‌عامل به صورت ناگهانی (مانند قطع برق، ری‌استارت اضطراری، یا بستن اجباری پنجره ترمینال) متوقف شود:

1. **بازپخش خودکار ژورنال کامیت (Journal Replay):** سیستم دارای سازوکار ژورنال دو فازی (`commit_journal`) است. هنگام راه‌اندازی بعدی سرور (`hub serve`)، کارهایی که در وضعیت `running` مانده بودند به صورت خودکار بازیابی می‌شوند: فایل‌هایی که روی دیسک ایجاد شده ولی پیش از ثبت تراکنش دیتابیس کرش رخ داده است، بر اساس هش ژورنال پاک‌سازی می‌شوند، `lesson.md` بازنویسی‌شده از نسخه قبلی‌اش برمی‌گردد، فایل‌هایی که پس از آن تغییر کرده‌اند دست نمی‌خورند و کار به وضعیت `failed/interrupted` منتقل می‌شود. هیچ فایل یتیم، ناتمام یا ناهماهنگ با پایگاه داده باقی نمی‌ماند.
2. **بررسی قفل تک‌نمونه‌ای (`.app/hub.lock`):** در صورت کرش شدید سیستم‌عامل، چنانچه پیام «LearningHub is running» یا «Another instance of Learning Hub is already running» مشاهده شد، ابتدا با بررسی Task Manager (ویندوز) یا `ps aux | grep hub` (لینوکس) مطمئن شوید پردازه پیشین خاتمه یافته است. با بسته‌شدن پردازه، قفل سیستم‌عامل به صورت خودکار آزاد می‌شود.
3. **پاک‌سازی پوشه‌های کاری و فایل‌های موقت:** پوشه‌های `.app/work/<job>` (ساندباکس اجرای AI) و `.app/staging/<job>` به همراه فایل‌های موقت موقتی (`*.tmp-*`) در زمان خاتمه یا لغو کارها و همچنین توسط چرخه دوره‌ای نگهداری خودکار (`maintenance`) پاک‌سازی می‌شوند و نیازی به مداخله دستی نیست.
4. **تلاش مجدد کار ناتمام:** کارهای قطع‌شده خودکار دوباره در صف می‌روند (تا `[jobs] auto_retry` بار، پیش‌فرض ۲). پس از آن، یا با `auto_retry = 0`، در پنل موضوع یا صفحه کارها دکمه «تلاش مجدد» را بزنید تا کار با ساندباکس و شناسه تازه آغاز شود.

## ساخت از سورس

```
make release   # آزمون‌ها، سپس dist/hub.exe و dist/hub
make vuln      # govulncheck (به دسترسی به vuln.go.dev نیاز دارد)
```

## چک‌لیست بررسی دستی روی ویندوز

پیش از استفاده روزمره، این موارد را یک‌بار روی ویندوز واقعی بررسی کنید:

- [ ] `hub.exe doctor` با `[OK] ready` تمام می‌شود.
- [ ] `hub.exe serve` اجرا و صفحه در مرورگر باز می‌شود؛ اجرای نمونه دوم با پیام «Another instance» رد می‌شود.
- [ ] ورود یک Roadmap، تولید درس، تولید تمرین و ارزیابی یک پاسخ با `agy` واقعی موفق است (و با `claude`/`codex` اگر از آن‌ها استفاده می‌کنید).
- [ ] لاگ Job در `.app/logs/jobs/<id>/` نشان می‌دهد argv با `--dangerously-skip-permissions` شروع می‌شود و `denied_actions` خالی است.
- [ ] لغو یک کار در حال اجرا، پردازش `agy` و فرزندانش را در Task Manager می‌بندد.
- [ ] بستن ناگهانی پنجره `hub.exe` هیچ پردازش `agy` یتیمی باقی نمی‌گذارد؛ در ویندوز حدود ۵ ثانیه مهلت خروج داده می‌شود و Job Object پردازه‌ها را خاتمه می‌دهد؛ اجرای دوباره کار نیمه‌تمام را «قطع‌شده» نشان می‌دهد (CR-I14).
- [ ] دکمه «باز کردن» فایل پاسخ را در ویرایشگر تنظیم‌شده باز می‌کند.
- [ ] مسیر طولانی (دایرکتوری پایه عمیق) و نام فارسی موضوع مشکلی ایجاد نمی‌کند.
- [ ] باز بودن فایل پاسخ در ویرایشگر هنگام ارزیابی باعث خطا یا بازنویسی نمی‌شود.

## Restoring a full backup

`hub restore --from learninghub-<date>.zip --to <new or empty folder>` unpacks a backup made by `hub backup` or Settings > Full backup.
It writes only into a new or empty folder, checks every file's size and SHA-256 against `manifest.json`, refuses unsafe paths, links, damaged files and a database newer than this hub, and removes everything it wrote if any check fails.
Afterwards set `base_dir` in `config.toml` to that folder and start the hub; a database from an older version is migrated at that start.

The ZIP holds `app.db`, `topics/`, `roadmaps/`, `profile.md`, `AGENTS.md`, the skills with your edits (`.agent/`) and the old versions of your profile (`.app/profile-history/`). It does not hold `config.toml`, the logs, the daily backups in `.app/backup/` or temporary folders.
A ZIP from an older hub still restores, but it has no skills: copy the old `.agent/` folder yourself if you edited one, otherwise the next start installs the default skills. A hub older than this change refuses a new ZIP ("unsafe path"), because it does not know `.agent/`; restore it with the current hub.
