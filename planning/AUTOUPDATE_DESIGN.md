# 🔄 تصميم التحديث الذاتي (Auto-Update) — 2026-06-15

> دراسة استشارية (Opus 4.8) + خطة تطبيق آمنة. مبني على فحص الكود الفعلي.

## الحقائق المثبتة (قبل التصميم)
- لا توجد نسخة (version) مضمّنة حالياً في الـ binary → نضيفها عبر ldflags.
- التشغيل عبر Scheduled Task (مو خدمة) — interactive user, HighestAvailable, IgnoreNew, RestartOnFailure.
- المسار الثابت: `C:\Program Files\Motech\motech-connect.exe` + `installSelfToStableLocation()` موجود.
- single-instance mutex: `Global\MotechConnectAgent`.
- يوجد `stopRunningAgent()` (taskkill لكل motech-connect عدا الـ PID الحالي).
- الـ heartbeat هو قناة الأوامر — هنا نضيف أمر التحديث.
- التوقيع: self-signed CA (ca.crt root + leaf codeSigning) عبر osslsigncode.

## المعمارية: backend-authoritative, signed-manifest pull

### المكوّنات
1. **Version مضمّنة** عبر ldflags: `-X motech-platform/agent/internal/agent.Version=X.Y.Z` + `var Version="dev"`.
2. **manifest من الباكند**: heartbeat reply يحمل `update_version, update_url, update_sha256, update_sig` (+ endpoint `/api/agent/update` للتفاصيل لاحقاً).
3. **updater module** في الـ agent (`update_windows.go`) من `applyCommands()`: compare → download → verify×3 → stage → swap → confirm.
4. **swap helper**: الـ exe الجديد يُشغَّل بـ `--apply-update` (مو .bat — موقّع، أأمن)؛ ينتظر خروج الأب، يبدّل الملف، يعيد تشغيل الـ task.
5. **مفتاح توقيع backend (Ed25519)** منفصل عن Authenticode: الأول يثبت "الباكند صرّح بهذا الهاش الآن"، الثاني يثبت "Al-Abbasi بنى الـ exe". جذرا ثقة مستقلّان = دفاع بعمق.

### التحقق الثلاثي (أهم نقطة أمنية)
قبل تشغيل أي exe جديد:
1. HTTPS TLS (نقل آمن).
2. SHA-256(الملف) == manifest.sha256 (سلامة).
3. توقيع Ed25519 على `version|sha256` بمفتاح الباكند (تصريح).
4. (ويندوز) Authenticode: WinVerifyTrust + السلسلة لـ Al-Abbasi Root + leaf subject == "Al-Abbasi Soft".
أي فشل → رفض التحديث. **التحديث المسموم = RCE على كل الفروع** → هذا الحاجز هو الأهم.

### آلية الاستبدال على ويندوز (لا يمكن استبدال exe جاري)
- Stage في نفس المجلد/القرص (`C:\Program Files\Motech\update\`) → الحركة النهائية rename ذرّي (مو نسخ عبر أقراص).
- الأب يُشغّل الـ exe الجديد كـ helper ثم يخرج + يحرّر الـ mutex.
- helper: ينتظر خروج الأب (≤30s) + stopRunningAgent → backup للقديم (.bak) → MoveFileEx REPLACE → إعادة تسجيل/تشغيل الـ task → الجديد يبدأ + heartbeat بالنسخة الجديدة.

### الذرّية + Rollback
- تحميل لـ `.part` ثم rename لـ `.exe` بعد الاكتمال فقط.
- احتفظ بـ `.bak`؛ لا تحذفه إلا بعد ما الجديد يشتغل ويرسل heartbeat بالنسخة الجديدة. فشل → rollback من .bak.

### staged rollout / kill-switch
- الباكند يقدر يثبّت نسخة (pin) أو يوقف تحديث سيّئ أسطولياً (rollout=halt) أو cohort.
- `min_version` يمنع downgrade.

## خطة التطبيق (مراحل)
1. **MVP الآمن (هذه الجولة):** Version عبر ldflags + heartbeat يحمل update fields + التحقق الثلاثي (SHA-256 + Ed25519 + Authenticode على ويندوز) + swap helper + backup/rollback.
2. لاحقاً: staged rollout/cohorts، صفحة releases في الداش بورد، changelog.

## المخاطر الكبرى + التخفيف
- 🔴 تحديث مسموم → RCE أسطولي: **التحقق الثلاثي** (Ed25519 backend + Authenticode + SHA-256). أكبر خطر، أقوى حاجز.
- 🟠 swap فاشل/قطع كهرباء: backup + rollback + verify-before-delete.
- 🟠 update loop/flapping: قارن version بدقة، لا تحدّث لنفس النسخة، احترم min_version.
- 🟡 mutex/تعدد نسخ: حرّر الـ mutex قبل spawn الـ helper.
