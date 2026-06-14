# 🧠 LEARNINGS — Motech Platform

> دروس مُستخلَصة من جلسات العمل. يحدّثه وكيل **Hermes** تلقائياً.
> الصيغة: `[التاريخ] الدرس — السياق — الحل/القاعدة`

---

## مفاتيح التشفير
- `[2026-06-05]` تغيير `MOTECH_KEY_ENCRYPTION_KEY` بعد إنشاء عملاء يكسر فك التشفير → **اضبطه مرة واحدة فقط** قبل أول عميل. (ADR-008)

## NetBird
- `[2026-06-05]` NetBird Cloud free يرفض `protocol:"ssh"` (422) — أقدم من v0.61 → **OpenSSH أساسي، NetBird SSH لاحقاً**.
- `[2026-06-05]` NetBird المدمج يستخدم port 22022 (ليس 22)، JWT auth افتراضياً، يحتاج `--disable-ssh-auth` لمصادقة المفتاح فقط.

## أجهزة العملاء (Windows)
- `[2026-06-05]` بعض الأجهزة تحجب SYSTEM scheduled tasks (Last Result 267011) → **الـ agent يعمل كـ INTERACTIVE USER** عبر LogonTrigger+BootTrigger+InteractiveToken.
- `[2026-06-05]` تصلّب logToFile: io.Discard أولاً، لا تكتب لـ stderr أبداً.

## النشر / التشغيل
- `[2026-06-05]` Caddy يعمل كمستخدم `caddy` ولا يقرأ `/home/work/` → للملفات الثابتة انشر في `/var/www/`، وللخدمات استخدم `reverse_proxy`.

---
_أضف دروساً جديدة أعلى كل قسم. حافظ على الإيجاز._

## الحالة (online/offline) — أُصلح 2026-06-09
- `[2026-06-09]` الحالة كانت تُخزَّن كنص ثابت ولا تنتهي → عميل متوقّف يبقى "online" للأبد. **الإصلاح:** دالة `effectiveStatus(stored, last_seen)` تُحسب وقت العرض (ListClients/GetClient)، عتبة `offlineThreshold=60s` (3 heartbeats مفقودة). pending/disabled لا تتأثر.
- `[2026-06-09]` اختبار E2E على لينكس: ممكن بناء الـ agent لـ linux (`go build ./cmd/agent`) وتشغيله على هذا الـ VM (NetBird متصل أصلاً) — register + heartbeat + rotate حقيقية. تثبيت المفاتيح/الخدمة = no-op على لينكس (آمن). agent.json يُحفظ في مسار ويندوز ثابت حتى على لينكس (hardcoded).

## اختبار SSH حقيقي في بيئة الـVM — 2026-06-09
- `[2026-06-09]` تأكيد E2E حقيقي للـ SSH على الـVM: مفتاح ولّده backend (فُكّ تشفيره من DB) → ركّبته في `~/.ssh/authorized_keys` → SSH نجح فعلياً. التدوير: المفتاح القديم → `Permission denied`، الجديد → نجح. (أثبت توليد المفتاح + التشفير/الفك + التدوير end-to-end).
- `[2026-06-09]` تذبذب: SSH عبر NetBird self-IP (الـVM لنفسه) قد يعمل timeout أحياناً (self-routing). للاختبار المحلي استخدم 127.0.0.1 — نفس sshd ونفس منطق المفاتيح.

## درس كبير من البحث العميق — 2026-06-09
- `[2026-06-09]` **الـ exe لم يكن يكرش.** "لا مخرجات / exit 1" سببها بيئة الاختبار: bash→ssh→Cloudflare quick-tunnel→sshd-on-Windows(PowerShell default shell)→cmd /c. الحل: (1) DefaultShell=cmd.exe على ويندوز، (2) بيئة اختبار حقيقية (QEMU/Azure) بدل النفق. الكود متين.
- `[2026-06-09]` Windows OpenSSH default shell = PowerShell منذ 2019 → يعيد تفسير الاقتباس مرتين. للأتمتة: اضبط DefaultShell=cmd عبر HKLM\SOFTWARE\OpenSSH.
- `[2026-06-09]` لوميض النوافذ صفر: ابنِ نسخة الخدمة بـ `-H windowsgui` (مو بس CREATE_NO_WINDOW للأطفال). cmd/agent حالياً console subsystem.
- `[2026-06-09]` ACL بالأسماء ('Administrators') يكسر على ويندوز غير الإنجليزي → استخدم SID (*S-1-5-32-544 / *S-1-5-18). حرج لقاعدة عملاء عربية.

## معلومات الاتصال (IP/المفاتيح) لا تظهر في الداش بورد — أُصلح 2026-06-15
- `[2026-06-15]` **السبب الجذري (مؤكَّد ومُختبَر):** `Connection` handler يستخدم `SELECT * FROM netbird_links` مع `db.Get(&nb)` و struct `models.NetbirdLink` كان **ناقص العمودين `ssh_enabled` و `ssh_applied`** (أُضيفا في migrations 004/005). sqlx يفشل الصف كله بخطأ `missing destination name ssh_enabled` (مُبتلع بـ `_ =`) → `nb.PeerID=nil` → الـ API يرجّع `<netbird-ip-pending>` رغم وجود الـ IP في الـ DB ⇒ الداش بورد يعرض IP/مفتاح فارغ/وهمي. **الحل:** إضافة الحقلين للـ struct.
- `[2026-06-15]` **درس تشغيلي حرج:** `go build ./...` يتحقق فقط ولا يكتب البايناري الذي يشغّله systemd (`backend/server`). بعد أي تعديل لازم: `go build -o server ./cmd/server` ثم `systemctl --user restart motech-backend`. وإلا الإصلاح لا يصل للخدمة الحيّة (ضيّعت دورة كاملة بسبب هذا).
- `[2026-06-15]` قاعدة عامة: أي `SELECT *` على جدول يتطور عبر migrations = هشّ. إمّا تُحدَّث الـ struct مع كل migration، أو يُستبدل بـ SELECT صريح للأعمدة المطلوبة.

## تدقيق شامل + تصليب 2026-06-15
- `[2026-06-15]` **قاعدة:** `SELECT *` + `db.Get(struct)` هشّ مع أي migration يضيف عمود. الحل المعتمد: helper واحد بأعمدة صريحة (`getNetbirdLink`) + COALESCE للأعمدة الجديدة + عدم ابتلاع الخطأ (`log` بدل `_ =`).
- `[2026-06-15]` **rate-limit للـ login:** middleware داخلي بلا تبعيات (fixed-window per-IP، 5/دقيقة) + 429+Retry-After. مُختبَر unit + live.
- `[2026-06-15]` **fail-fast للأسرار:** `config.validate()` يرفض التشغيل في `APP_ENV=production` لو `JWT_SECRET`/`MASTER_KEY` ضعيفة/افتراضية. dev يحذّر فقط. مُختبَر.
- `[2026-06-15]` **سجل النشاط:** `Connection` (GET) كان يسجّل "نسخ" عند كل فتح modal → ضخّم السجل. الحل: فصل العرض (GET، بلا تسجيل) عن النسخ الحقيقي (POST `/connection/copied` من زر النسخ). مُختبَر: فتح modal لا يزيد العداد، الضغط على نسخ يزيده +1.
- `[2026-06-15]` **درس:** لا تُعالج "خطأ" قبل إثباته بالبيانات — مفاتيح pending-rotation بدت عالقة لكنها صحيحة لعملاء pending (تنتظر أول تثبيت). فحص الـ DB منع لمساً خاطئاً كان سيكسر التسجيل.
