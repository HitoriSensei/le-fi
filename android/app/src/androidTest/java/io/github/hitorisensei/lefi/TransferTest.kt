package io.github.hitorisensei.lefi

import android.Manifest
import android.content.ContentValues
import android.content.Intent
import android.graphics.Bitmap
import android.net.Uri
import android.provider.MediaStore.Downloads
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.v2.createEmptyComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import com.google.zxing.BinaryBitmap
import com.google.zxing.RGBLuminanceSource
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader
import io.github.hitorisensei.lefi.go.mobile.Mobile
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.net.Socket
import java.net.URI
import java.util.Base64
import kotlin.random.Random

/** Runs whole transfers through the screens, with LEFI_LOCAL instead of a tunnel. */
@RunWith(AndroidJUnit4::class)
class TransferTest {
    @get:Rule
    val compose = createEmptyComposeRule()

    private val instrumentation = InstrumentationRegistry.getInstrumentation()
    private val context = instrumentation.targetContext
    private val created = mutableListOf<Uri>()

    @Before
    fun setUp() {
        Mobile.setLocalMode()
        listOf(Manifest.permission.POST_NOTIFICATIONS, Manifest.permission.CAMERA).forEach {
            instrumentation.uiAutomation.grantRuntimePermission(context.packageName, it)
        }
    }

    @After
    fun tearDown() {
        Transfers.cancel()
        Transfers.dismiss()
        created.forEach { context.contentResolver.delete(it, null, null) }
    }

    @Test
    fun sendsSharedFile() {
        val data = Random.nextBytes(3_000_000)
        launch(Intent(Intent.ACTION_SEND).putExtra(Intent.EXTRA_STREAM, createFile("zdjęcie.jpg", data)))
        waitForText("zdjęcie.jpg")
        compose.onNodeWithText(context.getString(R.string.create_link)).performClick()

        val link = waitForLink()
        waitForText(context.getString(R.string.share_link))
        assertEquals(link, readQrCode())

        val response = http(link, "GET")
        assertTrue(response.head, response.head.contains("zdjęcie.jpg"))
        assertArrayEquals(data, response.body)
        waitForText(context.getString(R.string.sent))
    }

    @Test
    fun receivesFileWithPassword() {
        launch(Intent(Intent.ACTION_MAIN))
        waitForText(context.getString(R.string.receive))
        compose.onNodeWithText(context.getString(R.string.receive)).performClick()
        compose.onNodeWithText(context.getString(R.string.receive_with_link)).performClick()
        compose.onNode(hasSetTextAction() and hasText(context.getString(R.string.password_optional))).performTextInput("pw")
        compose.onNodeWithText(context.getString(R.string.ok)).performClick()
        val link = waitForLink()

        assertTrue(http(link, "GET").head.contains("401"))
        val data = Random.nextBytes(500_000)
        assertTrue(http(link, "PUT", data, "pw", "a%20b.pdf").head.contains("200"))
        waitForText(context.getString(R.string.received))

        val file = (Transfers.state.value as TransferState.Done).file!!
        created += file.uri
        assertTrue(file.name, file.name.startsWith("a b") && file.name.endsWith(".pdf"))
        assertArrayEquals(data, context.contentResolver.openInputStream(file.uri)!!.use { it.readBytes() })
    }

    @Test
    fun cancelledTransferLeavesRoomForNext() {
        launch(Intent(Intent.ACTION_MAIN))
        repeat(2) {
            instrumentation.runOnMainSync { Transfers.start(context, Request.Receive(null, "")) }
            waitForLink()
            waitForText(context.getString(R.string.cancel))
            compose.onNodeWithText(context.getString(R.string.cancel)).performClick()
            waitForText(context.getString(R.string.send))
        }
    }

    private fun launch(intent: Intent) {
        ActivityScenario.launch<MainActivity>(intent.setClass(context, MainActivity::class.java))
    }

    private fun waitForText(text: String) = compose.waitUntil(TIMEOUT) {
        compose.onAllNodes(hasText(text)).fetchSemanticsNodes().isNotEmpty()
    }

    private fun waitForLink(): String {
        compose.waitUntil(TIMEOUT) { (Transfers.state.value as? TransferState.Running)?.link != null }
        return (Transfers.state.value as TransferState.Running).link!!
    }

    private fun createFile(name: String, data: ByteArray): Uri {
        val uri = context.contentResolver.insert(
            Downloads.EXTERNAL_CONTENT_URI,
            ContentValues().apply { put(Downloads.DISPLAY_NAME, name) },
        )!!
        created += uri
        context.contentResolver.openOutputStream(uri)!!.use { it.write(data) }
        return uri
    }

    private fun readQrCode(): String {
        val screen = instrumentation.uiAutomation.takeScreenshot().copy(Bitmap.Config.ARGB_8888, false)
        val pixels = IntArray(screen.width * screen.height)
        screen.getPixels(pixels, 0, screen.width, 0, 0, screen.width, screen.height)
        val source = RGBLuminanceSource(screen.width, screen.height, pixels)
        return QRCodeReader().decode(BinaryBitmap(HybridBinarizer(source))).text
    }

    private class Response(val head: String, val body: ByteArray)

    /** Bare sockets, as Android doesn't allow plain HTTP to its own clients. */
    private fun http(
        link: String, method: String, body: ByteArray = ByteArray(0), password: String? = null, filename: String? = null,
    ): Response {
        val uri = URI(link)
        Socket(uri.host, uri.port).use { socket ->
            val head = buildString {
                append("$method / HTTP/1.1\r\nHost: ${uri.authority}\r\nConnection: close\r\nContent-Length: ${body.size}\r\n")
                if (password != null) append("Authorization: Basic ${Base64.getEncoder().encodeToString("x:$password".toByteArray())}\r\n")
                if (filename != null) append("X-Le-Fi-Filename: $filename\r\n")
                append("\r\n")
            }
            socket.getOutputStream().apply { write(head.toByteArray()); write(body); flush() }
            val response = socket.getInputStream().readBytes()
            val end = String(response, Charsets.ISO_8859_1).indexOf("\r\n\r\n")
            return Response(String(response, 0, end), response.copyOfRange(end + 4, response.size))
        }
    }

    private companion object {
        const val TIMEOUT = 60_000L
    }
}
