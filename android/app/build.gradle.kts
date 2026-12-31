plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.compose.compiler)
}

// -PappVersion=v1.2.3, the release tag.
val appVersion = providers.gradleProperty("appVersion").getOrElse("0.0.0").removePrefix("v")
val keystore: String? = providers.environmentVariable("LEFI_KEYSTORE").orNull

android {
    namespace = "io.github.hitorisensei.lefi"
    compileSdk {
        version = release(37) { minorApiLevel = 1 }
    }
    ndkVersion = "28.2.13676358"

    defaultConfig {
        applicationId = "io.github.hitorisensei.lefi"
        minSdk = 29
        targetSdk = 36
        versionName = appVersion
        versionCode = appVersion.substringBefore('-').split('.')
            .fold(0) { code, part -> code * 1000 + part.toInt() }
            .coerceAtLeast(1)
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
    }

    signingConfigs {
        if (keystore != null) {
            create("release") {
                storeFile = file(keystore)
                storePassword = System.getenv("LEFI_KEYSTORE_PASSWORD")
                keyAlias = System.getenv("LEFI_KEY_ALIAS")
                keyPassword = System.getenv("LEFI_KEYSTORE_PASSWORD")
            }
        }
    }

    buildTypes {
        debug {
            applicationIdSuffix = ".debug"
        }
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"))
            signingConfig = signingConfigs.findByName("release")
        }
    }

    buildFeatures {
        compose = true
    }

    packaging {
        // Compresses the Go library in the APK, which makes the download
        // less than half the size.
        jniLibs.useLegacyPackaging = true
    }
}

dependencies {
    implementation(files("libs/lefi.aar"))
    implementation(platform(libs.compose.bom))
    implementation(libs.compose.material3)
    implementation(libs.activity.compose)
    implementation(libs.lifecycle.compose)
    implementation(libs.zxing)
    implementation(libs.zxing.embedded)

    androidTestImplementation(platform(libs.compose.bom))
    androidTestImplementation(libs.compose.test)
    androidTestImplementation(libs.test.runner)
    androidTestImplementation(libs.test.junit)
    debugImplementation(libs.compose.test.manifest)
}
