import javax.inject.Inject
import java.text.DateFormat
import java.text.SimpleDateFormat
import java.util.TimeZone
import org.gradle.api.DefaultTask
import org.gradle.api.tasks.Input
import org.gradle.api.tasks.InputFiles
import org.gradle.api.tasks.Optional
import org.gradle.api.tasks.TaskAction
import org.gradle.process.ExecOperations
import org.gradle.process.ExecResult

abstract class DockerCompose extends DefaultTask {

    @Inject
    abstract ExecOperations getExecOperations()

    @InputFiles
    List<File> composeFiles = []

    @Input
    @Optional
    String projectName

    @Input
    List<String> args = []

    private final DateFormat dateFormat = new SimpleDateFormat("yyyy-MM-dd'T'HH:mm:ss'Z'")
    private Date startTime

    DockerCompose() {
        dateFormat.timeZone = TimeZone.getTimeZone('UTC')
    }

    void composeFile(Object f) {
        composeFiles << project.file(f)
    }

    void projectName(String p) {
        projectName = p
    }

    void args(Object... args) {
        this.args += [*args]
    }

    void dumpLogs(Object outputFile, String service = '') {
        List<String> cmd = [*dockerCommand(), 'logs']
        if (startTime != null) {
            cmd += ['--since', dateFormat.format(startTime)]
        }
        if (service != '') {
            cmd << service
        }
        File output = project.file(outputFile)
        output.parentFile.mkdirs()
        new ProcessBuilder(*cmd)
            .redirectOutput(output)
            .redirectErrorStream(true)
            .start()
            .waitFor()
        println "Docker logs dumped to ${outputFile}"
    }

    @TaskAction
    void exec() {
        startTime = new Date()
        List<String> cmd = [*dockerCommand(), *args]
        ExecResult execResult = execOperations.exec { commandLine cmd }
        if (execResult.exitValue != 0) {
            println "\nDocker command failed: '${cmd}'"
            dumpLogs("build/docker-compose.log")
        }
        execResult.assertNormalExitValue()
    }

    private List<String> dockerCommand() {
        String dockerComposeV2Check = 'docker compose version'.execute().text
        List<String> cmd = dockerComposeV2Check.contains('Docker Compose')
            ? ['docker', 'compose'] : ['docker-compose']
        composeFiles.each { f ->
            cmd += ['-f', f.path]
        }
        if (projectName != null) {
            cmd += ['-p', projectName]
        }
        return cmd
    }

}
