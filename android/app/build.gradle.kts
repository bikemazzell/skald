import java.io.OutputStream
import java.net.URI
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.security.DigestInputStream
import java.security.MessageDigest

plugins {
    id("com.android.application")
}

android {
    namespace = "dev.skald.keyboard"
    compileSdk = 37

    defaultConfig {
        applicationId = "dev.skald.keyboard"
        minSdk = 29
        targetSdk = 37
        versionCode = 1
        versionName = "0.1.0"
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
        ndk.abiFilters.add("arm64-v8a")
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}

val aar = layout.projectDirectory.file("libs/sherpa-onnx-2.0.1.aar").asFile
val aarUrl = "https://github.com/k2-fsa/sherpa-onnx/releases/download/v2.0.1/${aar.name}"
val aarSha256 = "a8d09d1d32f3eb8520482c6d3d43fae674681c5b050385967c70a3c2c9bf0ee7"

fun verifyAar(file: File) {
    val sha256 = MessageDigest.getInstance("SHA-256")
    DigestInputStream(file.inputStream().buffered(), sha256).use {
        it.transferTo(OutputStream.nullOutputStream())
    }
    val actual = sha256.digest().joinToString("") { "%02x".format(it) }
    check(actual == aarSha256) {
        "${aar.name} SHA-256 mismatch: expected $aarSha256, got $actual"
    }
}

val fetchAar by tasks.registering {
    outputs.file(aar)
    outputs.upToDateWhen { false }
    doLast {
        if (aar.isFile) {
            verifyAar(aar)
        } else {
            Files.createDirectories(aar.parentFile.toPath())
            val partial = Files.createTempFile(aar.parentFile.toPath(), "sherpa-onnx-", ".part")
            try {
                val connection = URI(aarUrl).toURL().openConnection()
                connection.connectTimeout = 30_000
                connection.readTimeout = 30_000
                connection.getInputStream().use {
                    Files.copy(it, partial, StandardCopyOption.REPLACE_EXISTING)
                }
                verifyAar(partial.toFile())
                Files.move(partial, aar.toPath(), StandardCopyOption.ATOMIC_MOVE)
            } finally {
                Files.deleteIfExists(partial)
            }
        }
    }
}

tasks.named("preBuild") {
    dependsOn(fetchAar)
}

tasks.register<Exec>("budget") {
    workingDir(rootProject.projectDir)
    commandLine("../scripts/budget.sh", "kotlin", "950")
}

dependencies {
    implementation(files(aar).builtBy(fetchAar))
    implementation("androidx.core:core:1.18.0")
    testImplementation("junit:junit:4.13.2")
    androidTestImplementation("androidx.test.ext:junit:1.3.0")
    androidTestImplementation("androidx.test:runner:1.7.0")
}
