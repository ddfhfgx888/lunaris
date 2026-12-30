# kotlinx.serialization
-keepattributes *Annotation*, InnerClasses
-keepclassmembers @kotlinx.serialization.Serializable class ** { *** Companion; }
-keepclasseswithmembers class ** { kotlinx.serialization.KSerializer serializer(...); }
-keep,includedescriptorclasses class app.lunaris.**$$serializer { *; }
-dontwarn org.slf4j.**

# Keep WebView @JavascriptInterface callbacks (Turnstile / Live2D stage bridge) under R8 full mode
-keepclassmembers class * {
    @android.webkit.JavascriptInterface <methods>;
}

# JLatexMath uses reflection (MacroInfo / TeXFormulaSettings.xml) to invoke LaTeX macros and symbols
-keep class org.scilab.forge.jlatexmath.** { *; }
-keep class ru.noties.jlatexmath.** { *; }
-dontwarn org.scilab.forge.jlatexmath.**
-dontwarn ru.noties.jlatexmath.**
